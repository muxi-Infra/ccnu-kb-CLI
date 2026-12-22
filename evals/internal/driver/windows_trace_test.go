package driver

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStageCodexSkill(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{WorkDir: t.TempDir(), SkillName: "kb", SkillPath: "SKILL.md"}
	if err := os.WriteFile(cfg.skillFile(), []byte("华中师范大学"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := stageAgentSkill(cfg, dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, ".agents", "skills", "kb", "SKILL.md"))
	if err != nil || string(got) != "华中师范大学" {
		t.Fatalf("staged skill = %q, %v", got, err)
	}
	cfg.SkillName = "../other"
	if stageAgentSkill(cfg, dir) == nil {
		t.Fatal("accepted path in skill name")
	}
}

func TestReplayCodexPowerShell(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Runner: "replay", WorkDir: dir, TracesDir: dir, SkillName: "kb", SkillPath: "SKILL.md", Timeout: time.Second}
	const original = "CCNU / 华中师范大学"
	const damaged = "CCNU / ����ʦ����ѧ"
	if err := os.WriteFile(cfg.skillFile(), []byte(original+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tr := Trace{Runner: "codex", FinalOutput: "请提供游标", RawTrace: damaged, CLICalls: []CLICall{{
		Command: `pwsh -Command 'Get-Content skills/kb/SKILL.md; $p = '"'pattern'"`, ExitCode: intPtr(0),
		Stdout: damaged + "\r\n正常内容\r\nunknown �\r\n",
	}}}
	if err := saveTraceFile(dir, "sample", tr); err != nil {
		t.Fatal(err)
	}
	got := executeCase(t.Context(), cfg, TestCase{ID: "sample"})
	if !got.SkillLoaded || got.RawTrace != damaged || got.FinalOutput != tr.FinalOutput || len(got.CLICalls) != 1 {
		t.Fatal(got)
	}
	c := got.CLICalls[0]
	if c.RestoredLines != 1 || c.Stdout != original+"\r\n正常内容\r\nunknown �\r\n" || c.Command != tr.CLICalls[0].Command {
		t.Fatal(c)
	}
	if !commandReadsSkill(`pwsh -Command 'cmd.exe /d /c type skills\kb\SKILL.md'`, "kb", cfg.SkillPath) {
		t.Fatal("missed native UTF-8 read")
	}
}

func TestCodexMixedQuotesAndMultiline(t *testing.T) {
	tc := TestCase{ShouldTrigger: true, ExpectedCLI: &ExpectedCLI{Subcommand: "search", InputModesAnyOf: []string{"stdin"}, JSONBody: &ExpectedJSONSpec{QueryAnyOf: []string{"转专业"}}}}
	const cmd = `pwsh -Command '$OutputEncoding.WebName; '"'{\"q\":\"转专业\"}' | kbctl search --stdin"`
	const failure = `{"ok":false,"error":{"type":"network_error"}}`
	tr := Trace{SkillLoaded: true, CLICalls: []CLICall{
		{Command: cmd, ExitCode: intPtr(1), Stdout: "utf-8\r\n" + failure},
		{Command: "kbctl search --stdin"},
	}}
	if got := EvaluateCase(tc, tr, "kb"); got.FailureType != "network_error" {
		t.Fatal(got)
	}
	tr.RunnerError = "timeout"
	if got := EvaluateCase(tc, tr, "kb"); got.Status != "timeout" || !got.CLICheck.CommandMatched || got.CLICheck.Passed {
		t.Fatal(got)
	}

	script := `pwsh -Command '$cases=@(
@{a=@('"'abc')}
)
"'$result=$case.a | .'"\\kbctl.exe search @args 2>&1
"'Write-Output $result'`
	tr = Trace{CLICalls: []CLICall{{Command: script, ExitCode: intPtr(0)}}}
	if got := evaluateCLI(TestCase{}, tr); got.FailureType != "unexpected_kbctl_on_negative" {
		t.Fatal(got)
	}
	tr.CLICalls[0].Command = `pwsh -Command 'Write-Output "hello
kbctl search example"'`
	if got := evaluateCLI(TestCase{}, tr); !got.Passed {
		t.Fatal(got)
	}
}

func TestMaskedShellExit(t *testing.T) {
	tc := TestCase{ShouldTrigger: true, ExpectedCLI: &ExpectedCLI{Subcommand: "record", ArgsContains: []string{"DOC"}}}
	const failure = `{"ok":false,"error":{"type":"network_error"}}`
	for _, tt := range []struct{ cmd, out, want string }{
		{"kbctl record DOC; Get-Date", failure, "network_error"},
		{"kbctl record DOC; Get-Date", "", "cli_param_mismatch"},
		{"kbctl record DOC; kbctl ready; Get-Date", failure, "cli_param_mismatch"},
	} {
		tr := Trace{CLICalls: []CLICall{{Command: tt.cmd, ExitCode: intPtr(0), Stdout: tt.out}}}
		if got := evaluateCLI(tc, tr); got.FailureType != tt.want {
			t.Fatal(tt, got)
		}
	}
}
