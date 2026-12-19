package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ccnu-kb-cli/internal/evalrun"
)

// A test binary copied into a mock workspace must serve the same CLI as main.
func TestMain(m *testing.M) {
	if code, ok := evalrun.MockCLI(); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func TestRunnerIntegrity(t *testing.T) {
	for _, tt := range []struct {
		name string
		tr   Trace
		want string
	}{
		{"nonzero", Trace{RunnerExitCode: 7, FinalOutput: "answer"}, "error"},
		{"timeout", Trace{RunnerError: "timeout after 2m"}, "timeout"},
		{"empty", Trace{}, "error"},
		{"invalid", ParseTrace("codex", "{\"type\":", "", "kb", ""), "error"},
		{"failed turn", ParseTrace("codex", "{\"type\":\"turn.failed\"}", "", "kb", ""), "error"},
		{"normal negative", Trace{FinalOutput: "not applicable"}, "passed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := EvaluateCase(TestCase{}, tt.tr, "kb")
			if r.Status != tt.want || r.Passed != (tt.want == "passed") {
				t.Fatalf("%+v", r)
			}
		})
	}
	r := EvaluateCase(TestCase{ShouldTrigger: true}, Trace{SkillLoaded: true, FinalOutput: "  "}, "kb")
	if r.Passed || r.Status != "failed" || r.CLICheck.Passed {
		t.Fatal(r)
	}
}

func TestFailedSkillRead(t *testing.T) {
	for _, event := range []string{
		`{"type":"item.completed","item":{"type":"command_execution","command":"cat skills/kb/SKILL.md","exit_code":1}}`,
		`{"type":"item.completed","item":{"type":"command_execution","command":"echo skills/kb/SKILL.md","exit_code":0}}`,
		`{"type":"tool_use","id":"a","name":"read_file","input":{"path":"skills/kb/SKILL.md"}}
{"type":"tool_result","tool_use_id":"a","is_error":true}`,
		`{"type":"tool_use","id":"a","name":"bash","input":{"command":"cat skills/kb/SKILL.md"}}
{"type":"tool_result","tool_use_id":"a","exit_code":2}`,
	} {
		tr := ParseTrace("codex", event, "", "kb", "skills/kb/SKILL.md")
		if tr.SkillLoaded {
			t.Errorf("failed read counted: %v", tr)
		}
	}
}

func TestWindowsCommands(t *testing.T) {
	tc := TestCase{ShouldTrigger: true, ExpectedCLIPattern: strPtr(`^kbctl\b.*\bready\b`)}
	for _, command := range []string{
		`"C:\Program Files\PowerShell\7\pwsh.exe" -Command "kbctl ready"`,
		`"C:\\Program Files\\PowerShell\\7\\pwsh.exe" -Command '.\\kbctl.exe ready'`,
		`.\kbctl.exe ready`,
		`& "D:\My Tools\kbctl.exe" ready`,
		`Get-Date; .\kbctl.exe ready`,
		`/usr/bin/bash -lc '/opt/bin/kbctl ready'`,
	} {
		tr := Trace{SkillLoaded: true, CLICalls: []CLICall{{Command: command, ExitCode: intPtr(0)}}}
		if !evaluateCLI(tc, tr).Passed || evaluateCLI(TestCase{}, tr).Passed {
			t.Errorf("wrong command detection: %s", command)
		}
	}
	for _, command := range []string{`echo "kbctl ready"`, `kbctl ready; echo ok`, `Get-Command kbctl`} {
		if evaluateCLI(tc, Trace{CLICalls: []CLICall{{Command: command, ExitCode: intPtr(0)}}}).Passed {
			t.Errorf("incorrect pass: %s", command)
		}
	}
}

func TestMockOverridesExplicitURL(t *testing.T) {
	mock := startMockKBServer()
	defer mock.Close()
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(500) }))
	defer other.Close()
	for _, command := range []string{"kbctl --base-url " + other.URL + " info", "kbctl info --base-url=" + other.URL} {
		c := execLocalCommand(t.Context(), command, "", mock.URL)
		if c.Command != command || *c.ExitCode != 0 || !strings.Contains(c.Stdout, "0.2.0-mock") {
			t.Fatalf("%+v", c)
		}
	}
	c := execLocalCommand(t.Context(), "kbctl search --stdin", `{"q":"test"}`, mock.URL)
	if *c.ExitCode != 0 {
		t.Fatal(c)
	}
	for _, command := range []string{"echo test", "kbctl info; echo test", "kbctl info | cat", "kbctl info > file", "kbctl info && echo test"} {
		if *execLocalCommand(t.Context(), command, "", mock.URL).ExitCode == 0 {
			t.Errorf("accepted %s", command)
		}
	}
	dir := t.TempDir()
	if err := evalrun.Populate(t.TempDir(), dir, "", mock.URL); err != nil {
		t.Fatal(err)
	}
	bin := "kbctl"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(dir, bin), "info", "--base-url", other.URL)
	cmd.Env = evalrun.Environment(dir, mock.URL)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("0.2.0-mock")) {
		t.Fatalf("mock CLI: %v %s", err, out)
	}
	if hits.Load() != 0 {
		t.Fatalf("contacted other server %d times", hits.Load())
	}
}

func TestSecretsAndIsolation(t *testing.T) {
	const key = "example-key-private"
	t.Setenv("OPENAI_API_KEY", key)
	t.Setenv("PRIVATE_TOKEN", key)
	oldFlags, oldArgs := flag.CommandLine, os.Args
	defer func() { flag.CommandLine = oldFlags; os.Args = oldArgs }()
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	os.Args = []string{"test"}
	cfg := parseFlags()
	var buf bytes.Buffer
	flag.CommandLine.SetOutput(&buf)
	flag.PrintDefaults()
	if cfg.AgySkipPermissions || cfg.OpenAIAPIKey != key || strings.Contains(buf.String(), key) {
		t.Fatal("unsafe flag defaults")
	}
	if strings.Contains(strings.Join(evalrun.Environment(t.TempDir(), ""), " "), key) {
		t.Fatal("secret in child env")
	}
	tr := Trace{RawTrace: "Bearer abcdef", RunnerError: key, CLICalls: []CLICall{{Stdout: "password=abcdef", Stderr: key}}}
	redactTrace(&tr, key)
	raw, _ := json.Marshal(tr)
	if strings.Contains(string(raw), key) || strings.Contains(string(raw), "abcdef") {
		t.Fatal("secret in trace")
	}
	src, dst := t.TempDir(), t.TempDir()
	for _, path := range []string{".env", "README.md"} {
		if err := os.WriteFile(filepath.Join(src, path), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := evalrun.Populate(src, dst, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".env")); !os.IsNotExist(err) {
		t.Fatal("copied .env")
	}
	if _, err := os.Stat(filepath.Join(dst, "README.md")); err != nil {
		t.Fatal(err)
	}
}

func TestCustomNonzero(t *testing.T) {
	cfg := Config{Runner: "custom", RunnerCmd: "exit 7", Timeout: 30 * time.Second, WorkDir: t.TempDir()}
	tr := executeCase(context.Background(), cfg, TestCase{})
	if tr.RunnerExitCode != 7 || tr.RunnerError == "" || EvaluateCase(TestCase{}, tr, "").Passed {
		t.Fatalf("%+v", tr)
	}
}

func TestOpenAIMaxTurns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"1","function":{"name":"load_skill","arguments":"{\"name\":\"kb\"}"}}]}}]}`)
	}))
	defer srv.Close()
	cfg := Config{SkillName: "kb", SkillPath: "../skills/ccnu-kb-cli/SKILL.md", OpenAIBaseURL: srv.URL, MaxTurns: 1, Timeout: time.Second * 5}
	tr := runOpenAI(t.Context(), cfg, TestCase{})
	if !tr.SkillLoaded || tr.RunnerError == "" {
		t.Fatal(tr)
	}
}
