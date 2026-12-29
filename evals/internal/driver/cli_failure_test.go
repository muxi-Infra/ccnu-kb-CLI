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
	cases, err := loadDataset("../../dataset_cli_spec.jsonl")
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

func TestAllowExitCodesForRealBackendScenarios(t *testing.T) {
	cases, err := loadDataset("../../dataset_cli_spec.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	hp07List, err := filterCases(cases, "hp-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	hp07 := hp07List[0]
	hp09List, err := filterCases(cases, "hp-09", 0)
	if err != nil {
		t.Fatal(err)
	}
	hp09 := hp09List[0]

	batchCmd := "kbctl record DOC-004049c93f0b2308 DOC-00a1b2c3d4e5f607 DOC-009876543210abcd --meta-only"
	// Exit 5 partial success (1 hit + 2 404s) should pass Layer 1 and qualify for Layer 2 Judge.
	partialStdout := `{"ok":false,"command":"record","data":{"total":3,"succeeded":1,"failed":2,"results":[{"id":"DOC-004049c93f0b2308","ok":true},{"id":"DOC-00a1b2c3d4e5f607","ok":false,"error":{"type":"not_found","code":"record_not_found","http_status":404}}]}}`
	trPartial := Trace{SkillLoaded: true, FinalOutput: "1条成功，2条404", CLICalls: []CLICall{{Command: batchCmd, ExitCode: intPtr(5), Stdout: partialStdout}}}
	res := EvaluateCase(hp07, trPartial, "ccnu-kb-cli")
	if !res.Passed || !res.CLICheck.Passed {
		t.Fatalf("hp-07 exit 5 partial_success should pass Layer 1: %+v", res)
	}
	if ok, reason := ShouldRunJudge(hp07, res, trPartial, false); !ok {
		t.Fatalf("hp-07 exit 5 should enter Layer 2 Judge, got skip: %s", reason)
	}

	// Exit 1/3 with network_error in batch results must STILL fail as network_error.
	netStdout := `{"ok":false,"command":"record","data":{"total":3,"succeeded":0,"failed":3,"results":[{"id":"DOC-004049c93f0b2308","ok":false,"error":{"type":"network_error","code":"network_error"}}]}}`
	resNet := EvaluateCase(hp07, Trace{SkillLoaded: true, FinalOutput: "err", CLICalls: []CLICall{{Command: batchCmd, ExitCode: intPtr(3), Stdout: netStdout}}}, "ccnu-kb-cli")
	if resNet.Passed || resNet.Status != "error" || resNet.FailureType != "network_error" {
		t.Fatalf("hp-07 network_error must still fail as error: %+v", resNet)
	}

	// hp-09: exit 3 with structured /v1/readyz checks JSON passes Layer 1, whereas network_error fails.
	unreadyStdout := `{"ok":false,"command":"ready","data":{"ok":false,"checks":{"postgres":{"ok":true},"qdrant":{"ok":false}}}}`
	trUnready := Trace{SkillLoaded: true, FinalOutput: "qdrant 未就绪", CLICalls: []CLICall{{Command: "kbctl ready", ExitCode: intPtr(3), Stdout: unreadyStdout}}}
	resReady := EvaluateCase(hp09, trUnready, "ccnu-kb-cli")
	if !resReady.Passed {
		t.Fatalf("hp-09 exit 3 with readyz checks payload should pass Layer 1: %+v", resReady)
	}
	resReadyNet := EvaluateCase(hp09, Trace{SkillLoaded: true, FinalOutput: "连不上", CLICalls: []CLICall{{Command: "kbctl ready", ExitCode: intPtr(3), Stderr: `{"ok":false,"error":{"type":"network_error"}}`}}}, "ccnu-kb-cli")
	if resReadyNet.Passed || resReadyNet.FailureType != "network_error" {
		t.Fatalf("hp-09 network_error must still report network_error: %+v", resReadyNet)
	}
}
