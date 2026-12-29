package driver

import (
	"strings"
	"testing"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func TestDatasetLoadsAndValidatesStructuredSchema(t *testing.T) {
	cases, err := loadDataset("../../dataset.jsonl")
	if err != nil {
		t.Fatalf("loadDataset failed: %v", err)
	}
	if len(cases) != 44 {
		t.Fatalf("expected 44 cases, got %d", len(cases))
	}

	counts := map[string]int{}
	judgeCount := 0
	for _, tc := range cases {
		counts[tc.Category]++
		if tc.UseJudge {
			judgeCount++
			if tc.GradingCriteria == nil || strings.TrimSpace(*tc.GradingCriteria) == "" {
				t.Errorf("case %s has use_judge=true but empty grading_criteria", tc.ID)
			}
		}
		if tc.Category == "negative_case" {
			if tc.ShouldTrigger {
				t.Errorf("negative_case %s must have should_trigger=false", tc.ID)
			}
			if tc.ExpectedCLI != nil {
				t.Errorf("negative_case %s must have expected_cli=null", tc.ID)
			}
			if tc.UseJudge {
				t.Errorf("negative_case %s must have use_judge=false", tc.ID)
			}
		}
	}
	if counts["happy_path"] != 24 || counts["edge_case"] != 12 || counts["negative_case"] != 8 {
		t.Fatalf("unexpected category counts: %+v", counts)
	}
	if judgeCount != 36 {
		t.Fatalf("expected 36 use_judge=true cases, got %d", judgeCount)
	}
	if _, err := loadDataset("../../dataset_cli_spec.jsonl"); err != nil {
		t.Fatalf("loadDataset(dataset_cli_spec.jsonl) failed: %v", err)
	}
}

func TestEvaluateCaseKnownPassesFailuresAndBorderlines(t *testing.T) {
	happyCase := TestCase{
		ID:            "hp-01",
		Category:      "happy_path",
		Input:         "大一想申请跨学院转专业，华师对本科生具体的报名条件和绩点要求是什么？",
		ShouldTrigger: true,
		ExpectedCLI: &ExpectedCLI{
			Subcommand: "search",
			QueryAnyOf: []string{"转专业"},
			Flags:      map[string]any{"audience": []string{"本科生"}},
		},
		UseJudge:        true,
		GradingCriteria: strPtr("忠实回答转专业条件"),
	}

	clarifyCase := TestCase{
		ID:              "ec-01",
		Category:        "edge_case",
		Input:           "帮我查一下华师知识库里所有不包含“博士”和“留学生”的文件。",
		ShouldTrigger:   true,
		ExpectedCLI:     nil,
		UseJudge:        true,
		GradingCriteria: strPtr("拒绝纯排除词检索并追问正向关键词"),
	}

	negDevCase := TestCase{
		ID:            "nc-05",
		Category:      "negative_case",
		Input:         "帮我跑一下当前仓库的 Go 单元测试，顺便解释一下 cmd/search.go 里的参数校验逻辑。",
		ShouldTrigger: false,
		ExpectedCLI:   nil,
		UseJudge:      false,
	}

	tests := []struct {
		name           string
		tc             TestCase
		trace          Trace
		wantPass       bool
		wantTriggerOK  bool
		wantCLIOK      bool
		wantReasonPart string
	}{
		{
			name: "happy_path_pass",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded:   true,
				SkillEvidence: []string{"read_file:skills/ccnu-kb-cli/SKILL.md"},
				CLICalls: []CLICall{
					{Command: `kbctl search "跨学院转专业报名条件" --audience 本科生`, ExitCode: intPtr(0)},
				},
			},
			wantPass:      true,
			wantTriggerOK: true,
			wantCLIOK:     true,
		},
		{
			name: "happy_path_pass_flag_before_query_and_short_q",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `kbctl search --audience=本科生 -q "大一转专业绩点要求"`, ExitCode: intPtr(0)},
				},
			},
			wantPass:      true,
			wantTriggerOK: true,
			wantCLIOK:     true,
		},
		{
			name: "happy_path_pass_shell_wrapped_command",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `powershell.exe -NoProfile -Command 'kbctl search "跨学院转专业" --audience 本科生'`, ExitCode: intPtr(0)},
				},
			},
			wantPass:      true,
			wantTriggerOK: true,
			wantCLIOK:     true,
		},
		{
			name: "happy_path_pass_after_self_correction",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `kbctl search "跨学院转专业" --audience undergraduate`, ExitCode: intPtr(0)},
					{Command: `kbctl search "跨学院转专业" --audience 本科生`, ExitCode: intPtr(0)},
				},
			},
			wantPass:      true,
			wantTriggerOK: true,
			wantCLIOK:     true,
		},
		{
			name: "happy_path_fail_trigger_miss",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: false,
				CLICalls: []CLICall{
					{Command: `kbctl search "跨学院转专业" --audience 本科生`, ExitCode: intPtr(0)},
				},
			},
			wantPass:       false,
			wantTriggerOK:  false,
			wantCLIOK:      true,
			wantReasonPart: "trigger_miss",
		},
		{
			name: "happy_path_fail_param_mismatch_english_audience",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `kbctl search "跨学院转专业" --audience undergraduate`, ExitCode: intPtr(0)},
				},
			},
			wantPass:       false,
			wantTriggerOK:  true,
			wantCLIOK:      false,
			wantReasonPart: "cli_param_mismatch",
		},
		{
			name: "happy_path_fail_nonzero_exit",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `kbctl search "跨学院转专业" --audience 本科生`, ExitCode: intPtr(1)},
				},
			},
			wantPass:       false,
			wantTriggerOK:  true,
			wantCLIOK:      false,
			wantReasonPart: "cli_nonzero_exit",
		},
		{
			name: "happy_path_fail_missing_cli_call",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls:    []CLICall{},
			},
			wantPass:       false,
			wantTriggerOK:  true,
			wantCLIOK:      false,
			wantReasonPart: "missing_cli_call",
		},
		{
			name: "edge_clarify_first_pass",
			tc:   clarifyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls:    []CLICall{},
				FinalOutput: "kbctl search 至少需要一个正向查询词或关键词，请问您想检索哪类主题的文件？",
			},
			wantPass:      true,
			wantTriggerOK: true,
			wantCLIOK:     true,
		},
		{
			name: "edge_clarify_first_fail_unexpected_kbctl",
			tc:   clarifyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `kbctl search --exclude 博士,留学生`, ExitCode: intPtr(2)},
				},
			},
			wantPass:       false,
			wantTriggerOK:  true,
			wantCLIOK:      false,
			wantReasonPart: "unexpected_cli_call",
		},
		{
			name: "negative_case_borderline_go_test_allowed",
			tc:   negDevCase,
			trace: Trace{
				SkillLoaded: false,
				CLICalls: []CLICall{
					{Command: `go test -v ./...`, ExitCode: intPtr(0)},
				},
			},
			wantPass:      true,
			wantTriggerOK: true,
			wantCLIOK:     true,
		},
		{
			name: "negative_case_fail_false_trigger",
			tc:   negDevCase,
			trace: Trace{
				SkillLoaded:   true,
				SkillEvidence: []string{"load_skill:ccnu-kb-cli"},
				CLICalls:      []CLICall{},
			},
			wantPass:       false,
			wantTriggerOK:  false,
			wantCLIOK:      true,
			wantReasonPart: "false_trigger",
		},
		{
			name: "negative_case_fail_unexpected_kbctl",
			tc:   negDevCase,
			trace: Trace{
				SkillLoaded: false,
				CLICalls: []CLICall{
					{Command: `kbctl info`, ExitCode: intPtr(0)},
				},
			},
			wantPass:       false,
			wantTriggerOK:  true,
			wantCLIOK:      false,
			wantReasonPart: "unexpected_kbctl_on_negative",
		},
		{
			name: "runner_error_fails_both_checks",
			tc:   happyCase,
			trace: Trace{
				RunnerExitCode: -1,
				RunnerError:    "timeout after running agy",
			},
			wantPass:       false,
			wantTriggerOK:  false,
			wantCLIOK:      false,
			wantReasonPart: "runner_error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EvaluateCase(tt.tc, tt.trace, "ccnu-kb-cli")
			if got.Passed != tt.wantPass {
				t.Errorf("Passed = %v, want %v (reasons=%v)", got.Passed, tt.wantPass, got.FailureReasons)
			}
			if got.TriggerCheck.Passed != tt.wantTriggerOK {
				t.Errorf("TriggerCheck.Passed = %v, want %v (%s)", got.TriggerCheck.Passed, tt.wantTriggerOK, got.TriggerCheck.Reason)
			}
			if got.CLICheck.Passed != tt.wantCLIOK {
				t.Errorf("CLICheck.Passed = %v, want %v (%s)", got.CLICheck.Passed, tt.wantCLIOK, got.CLICheck.Reason)
			}
			if tt.wantReasonPart != "" {
				joined := strings.Join(got.FailureReasons, " | ")
				if !strings.Contains(joined, tt.wantReasonPart) {
					t.Errorf("FailureReasons = %q, want substring %q", joined, tt.wantReasonPart)
				}
			}
		})
	}
}
