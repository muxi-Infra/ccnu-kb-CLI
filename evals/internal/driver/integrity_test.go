package driver

import (
	"bytes"
	"context"
	"encoding/json"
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

// A test binary copied into a pinned workspace must serve the same CLI as main.
func TestMain(m *testing.M) {
	if code, ok := evalrun.PinnedCLI(); ok {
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
	endpoint := evalrun.KBEndpoint{BaseURL: mock.URL, Mock: true}
	for _, addr := range []string{"http://kb.example.org", "https://127.0.0.1"} {
		if err := (evalrun.KBEndpoint{BaseURL: addr, Mock: true}).Validate(); err == nil {
			t.Errorf("accepted unsafe mock endpoint %q", addr)
		}
	}
	checkPinnedCLI(t, endpoint)
}

func TestKBBaseURLOverridesExplicitURL(t *testing.T) {
	mock := startMockKBServer()
	defer mock.Close()
	// Require the path prefix on every request.
	mux := http.NewServeMux()
	mux.Handle("/kb/", http.StripPrefix("/kb", mock.Config.Handler))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cfg := Config{KBBaseURL: srv.URL + "/kb/"}
	checkPinnedCLI(t, cfg.kbEndpoint())
}

func checkPinnedCLI(t *testing.T, endpoint evalrun.KBEndpoint) {
	t.Helper()
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(500) }))
	defer other.Close()
	t.Setenv("CCNU_KB_BASE_URL", other.URL)
	for _, command := range []string{"kbctl info", "kbctl --base-url " + other.URL + " info", "kbctl info --base-url=" + other.URL} {
		c := execLocalCommand(t.Context(), command, "", endpoint)
		if c.Command != command || *c.ExitCode != 0 || !strings.Contains(c.Stdout, "0.2.0-mock") {
			t.Fatalf("%+v", c)
		}
	}
	if c := execLocalCommand(t.Context(), "kbctl info --base-url invalid", "", endpoint); *c.ExitCode != 2 {
		t.Fatalf("skipped original URL validation: %+v", c)
	}
	c := execLocalCommand(t.Context(), "kbctl search --stdin", `{"q":"test"}`, endpoint)
	if *c.ExitCode != 0 {
		t.Fatal(c)
	}
	for _, command := range []string{"echo test", "kbctl info; echo test", "kbctl info | cat", "kbctl info > file", "kbctl info && echo test"} {
		if *execLocalCommand(t.Context(), command, "", endpoint).ExitCode == 0 {
			t.Errorf("accepted %s", command)
		}
	}
	dir := t.TempDir()
	if err := evalrun.Populate(t.TempDir(), dir, "", endpoint); err != nil {
		t.Fatal(err)
	}
	bin := "kbctl"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(dir, bin), "info", "--base-url", other.URL)
	cmd.Env = evalrun.Environment(dir, other.URL)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("0.2.0-mock")) {
		t.Fatalf("pinned CLI: %v %s", err, out)
	}
	if hits.Load() != 0 {
		t.Fatalf("contacted other server %d times", hits.Load())
	}
}

func TestSecretsAndIsolation(t *testing.T) {
	const key = "example-key-private"
	t.Setenv("OPENAI_API_KEY", key)
	t.Setenv("PRIVATE_TOKEN", key)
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
	if err := evalrun.Populate(src, dst, "", evalrun.KBEndpoint{}); err != nil {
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
	cfg := Config{SkillName: "kb", SkillPath: "../../../skills/ccnu-kb-cli/SKILL.md", OpenAIBaseURL: srv.URL, MaxTurns: 1, Timeout: time.Second * 5}
	tr := runOpenAI(t.Context(), cfg, TestCase{})
	if !tr.SkillLoaded || tr.RunnerError == "" {
		t.Fatal(tr)
	}
}
