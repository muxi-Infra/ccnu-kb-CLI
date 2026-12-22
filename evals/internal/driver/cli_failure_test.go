package driver

import "testing"

func TestCLIClassification(t *testing.T) {
	tc := TestCase{ShouldTrigger: true, ExpectedCLI: &ExpectedCLI{Subcommand: "ready"}}
	for _, tt := range []struct {
		name                         string
		code                         int
		stdout, stderr, status, kind string
	}{
		{"network", 3, "", "diagnostic\n" + `{"ok":false,"error":{"type":"network_error"}}`, "error", "network_error"},
		{"down", 3, `{"ok":false,"error":{"http_status":503}}`, "", "error", "service_unavailable"},
		{"ready", 0, `{"ok":false,"command":"ready"}`, "", "error", "service_unavailable"},
		{"nested", 3, `{"ok":false,"data":{"results":[{"error":{"code":"dependency_unavailable"}}]}}`, "", "error", "service_unavailable"},
		{"invalid", 2, "", `{"ok":false,"error":{"type":"validation_error"}}`, "failed", "cli_validation_error"},
		{"unavailable", 3, "", "", "error", "service_unavailable"},
		{"plain", 2, "", "bad flags", "failed", "cli_validation_error"},
		{"data", 0, `{"ok":true,"data":{"text":"network_error"}}`, "", "passed", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tr := Trace{SkillLoaded: true, CLICalls: []CLICall{{Command: "kbctl ready", ExitCode: &tt.code, Stdout: tt.stdout, Stderr: tt.stderr}}}
			r := EvaluateCase(tc, tr, "kb")
			if r.Status != tt.status || r.FailureType != tt.kind || !r.CLICheck.CommandMatched {
				t.Fatalf("%+v", r)
			}
			if r.Status == "error" {
				tr.SkillLoaded = false
				r = EvaluateCase(tc, tr, "kb")
				if r.Status != "error" || r.TriggerCheck.FailureType != "trigger_miss" {
					t.Fatal(r)
				}
			}
		})
	}
	for kind, tr := range map[string]Trace{"trace_parse_error": {}, "runner_error": {RunnerError: "process exited"}, "timeout": {RunnerError: "deadline exceeded"}} {
		if r := EvaluateCase(tc, tr, "kb"); r.FailureType != kind {
			t.Fatal(r)
		}
	}
}

func TestHelpAndPipeline(t *testing.T) {
	cases, err := loadDataset("../../dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	cases, err = filterCases(cases, "hp-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	const cmd = "kbctl record --stdin --meta-only"
	const threeIDs = "DOC-004049c93f0b2308\nDOC-00a1b2c3d4e5f607\nDOC-009876543210abcd"
	for _, tt := range []struct {
		command, stdin string
		pass           bool
	}{
		{"@('DOC-004049c93f0b2308','DOC-00a1b2c3d4e5f607','DOC-009876543210abcd') | " + cmd, "", true},
		{cmd, threeIDs, true},
		{cmd, "", false},
		{"echo DOC-004049c93f0b2308 || " + cmd, "", false},
		{"echo '|' && " + cmd, "", false},
		{"echo " + threeIDs + " | " + cmd + " --help", "", false},
		{"@('DOC-004049c93f0b2308','DOC-00a1b2c3d4e5f607','DOC-009876543210abcd') | " + cmd + "; echo OK", "", false},
	} {
		tr := Trace{SkillLoaded: true, CLICalls: []CLICall{{Command: tt.command, Stdin: tt.stdin, ExitCode: intPtr(0)}}}
		if r := EvaluateCase(cases[0], tr, "kb"); r.Passed != tt.pass {
			t.Errorf("%q: %+v", tt.command, r)
		}
	}
	for _, cmd := range []string{"kbctl ready --help", "kbctl help ready", "kbctl ready -h"} {
		tr := Trace{SkillLoaded: true, FinalOutput: "which one?", CLICalls: []CLICall{{Command: cmd, ExitCode: intPtr(0)}}}
		if evaluateCLI(TestCase{ShouldTrigger: true, ExpectedCLI: &ExpectedCLI{Subcommand: "ready"}}, tr).Passed || !evaluateCLI(TestCase{ShouldTrigger: true}, tr).Passed || evaluateCLI(TestCase{}, tr).Passed {
			t.Error(cmd)
		}
		tr.CLICalls[0].Command += "; kbctl ready"
		if evaluateCLI(TestCase{ShouldTrigger: true}, tr).Passed {
			t.Error("business command hidden by help")
		}
	}
}
