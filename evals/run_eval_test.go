package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func TestDatasetLoadsAndRegexesCompile(t *testing.T) {
	cases, err := loadDataset("dataset.jsonl")
	if err != nil {
		t.Fatalf("loadDataset failed: %v", err)
	}
	if len(cases) != 20 {
		t.Fatalf("expected 20 cases, got %d", len(cases))
	}

	counts := map[string]int{}
	for _, tc := range cases {
		counts[tc.Category]++
		if tc.ExpectedCLIPattern != nil {
			if _, err := regexp.Compile(*tc.ExpectedCLIPattern); err != nil {
				t.Errorf("case %s has invalid Go regex %q: %v", tc.ID, *tc.ExpectedCLIPattern, err)
			}
		}
		if tc.Category == "negative_case" {
			if tc.ShouldTrigger {
				t.Errorf("negative_case %s must have should_trigger=false", tc.ID)
			}
			if tc.ExpectedCLIPattern != nil {
				t.Errorf("negative_case %s must have expected_cli_pattern=null", tc.ID)
			}
		}
	}
	if counts["happy_path"] != 10 || counts["edge_case"] != 5 || counts["negative_case"] != 5 {
		t.Fatalf("unexpected category counts: %+v", counts)
	}
}

func TestEvaluateCaseKnownPassesFailuresAndBorderlines(t *testing.T) {
	happyCase := TestCase{
		ID:                 "hp-01",
		Category:           "happy_path",
		Input:              "大一想申请跨学院转专业，华师对本科生具体的报名条件和绩点要求是什么？",
		ShouldTrigger:      true,
		ExpectedCLIPattern: strPtr(`^kbctl\b.*\bsearch\b.*(?:转专业.*--audience(?: +|=)["']?本科生["']?|--audience(?: +|=)["']?本科生["']?.*转专业)`),
	}

	clarifyCase := TestCase{
		ID:                 "ec-01",
		Category:           "edge_case",
		Input:              "帮我查一下华师知识库里所有不包含“博士”和“留学生”的文件。",
		ShouldTrigger:      true,
		ExpectedCLIPattern: nil,
	}

	negDevCase := TestCase{
		ID:                 "nc-05",
		Category:           "negative_case",
		Input:              "帮我跑一下当前仓库的 Go 单元测试，顺便解释一下 cmd/search.go 里的参数校验逻辑。",
		ShouldTrigger:      false,
		ExpectedCLIPattern: nil,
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
			name: "happy_path_fail_pattern_mismatch_english_audience",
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
			wantReasonPart: "cli_pattern_mismatch",
		},
		{
			name: "happy_path_fail_nonzero_exit",
			tc:   happyCase,
			trace: Trace{
				SkillLoaded: true,
				CLICalls: []CLICall{
					{Command: `kbctl search "跨学院转专业" --audience 本科生`, ExitCode: intPtr(3)},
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

func TestParseTraceCodexAndClaudeAndNoFalseSkillLoad(t *testing.T) {
	t.Run("codex_jsonl", func(t *testing.T) {
		codexOut := strings.Join([]string{
			`{"type":"item.completed","item":{"type":"command_execution","command":"pwsh -NoProfile -Command 'Get-Content skills/ccnu-kb-cli/SKILL.md'","exit_code":0,"aggregated_output":"# Skill"}}`,
			`{"type":"item.completed","item":{"type":"command_execution","command":"pwsh -NoProfile -Command 'kbctl ready'","exit_code":0,"aggregated_output":"{\"ok\":true}"}}`,
			`{"type":"item.completed","item":{"type":"agent_message","text":"服务后端依赖均已就绪。"}}`,
		}, "\n")
		tr := ParseTrace("codex", codexOut, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if !tr.SkillLoaded {
			t.Fatalf("expected SkillLoaded=true for codex reading SKILL.md")
		}
		if len(tr.CLICalls) != 2 {
			t.Fatalf("expected 2 CLI calls, got %d", len(tr.CLICalls))
		}
		if tr.CLICalls[1].ExitCode == nil || *tr.CLICalls[1].ExitCode != 0 {
			t.Fatalf("expected exit_code=0 on kbctl ready, got %+v", tr.CLICalls[1].ExitCode)
		}
		if tr.FinalOutput != "服务后端依赖均已就绪。" {
			t.Fatalf("unexpected FinalOutput: %q", tr.FinalOutput)
		}
	})

	t.Run("claude_or_agy_stream_json", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"read_file","input":{"Path":"d:\\Code\\ccnu-kb-CLI\\skills\\ccnu-kb-cli\\SKILL.md"}}]}}`,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"call_2","name":"run_command","input":{"CommandLine":"kbctl --base-url http://10.10.0.8:8000 info"}}]}}`,
			`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_2","content":"Command exited with code 0\n{\"ok\":true}"}]}}`,
			`{"type":"result","result":"当前版本为 0.2.0，app_mode 为 full。"}`,
		}, "\n")
		tr := ParseTrace("agy", stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if !tr.SkillLoaded {
			t.Fatalf("expected SkillLoaded=true for read_file on SKILL.md")
		}
		if len(tr.CLICalls) != 1 || tr.CLICalls[0].ExitCode == nil || *tr.CLICalls[0].ExitCode != 0 {
			t.Fatalf("expected 1 CLI call with exit_code=0, got %+v", tr.CLICalls)
		}
		if !strings.Contains(tr.FinalOutput, "0.2.0") {
			t.Fatalf("unexpected FinalOutput: %q", tr.FinalOutput)
		}
	})

	t.Run("mentioning_skill_name_in_text_does_not_mark_loaded", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"你的问题关于武汉大学，不属于 ccnu-kb-cli 的范围。"}]}}`,
			`{"type":"result","result":"你的问题关于武汉大学，不属于 ccnu-kb-cli 的范围。"}`,
		}, "\n")
		tr := ParseTrace("agy", stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if tr.SkillLoaded {
			t.Fatalf("mere text mention of ccnu-kb-cli must NOT mark SkillLoaded=true (evidence=%v)", tr.SkillEvidence)
		}
	})
}

func TestReplayEndToEndWritesResultsJSONL(t *testing.T) {
	tmpDir := t.TempDir()
	tracesDir := filepath.Join(tmpDir, "traces")
	if err := os.MkdirAll(tracesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := saveTraceFile(tracesDir, "hp-09", Trace{
		Runner:        "replay",
		SkillLoaded:   true,
		SkillEvidence: []string{"load_skill:ccnu-kb-cli"},
		CLICalls:      []CLICall{{Command: "kbctl ready", ExitCode: intPtr(0)}},
		FinalOutput:   "ready ok",
		RawTrace:      "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveTraceFile(tracesDir, "nc-01", Trace{
		Runner:      "replay",
		SkillLoaded: false,
		CLICalls:    []CLICall{},
		FinalOutput: "这是武汉大学的政策，不触发华师知识库。",
		RawTrace:    "{}",
	}); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(tmpDir, "results.jsonl")
	cfg := Config{
		RunsDir:     filepath.Join(tmpDir, "runs"),
		DatasetPath: "dataset.jsonl",
		OutputPath:  outPath,
		TracesDir:   tracesDir,
		Runner:      "replay",
		SkillName:   "ccnu-kb-cli",
		SkillPath:   filepath.Join("skills", "ccnu-kb-cli", "SKILL.md"),
		WorkDir:     "..",
		OnlyIDs:     "hp-09,nc-01",
		Concurrency: 2,
		FailUnder:   100,
	}
	if err := run(cfg); err != nil {
		t.Fatalf("replay run failed: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read results.jsonl: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 result lines, got %d", len(lines))
	}
}
