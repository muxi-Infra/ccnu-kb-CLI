package driver

import (
	"strings"
	"testing"
	"time"
)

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

func TestParseTraceAgyNativeStreamJSON(t *testing.T) {
	t.Run("happy_path_read_skill_and_run_command", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"event":"init","conversation_id":"conv-1","init":{"cwd":"D:\\Temp\\kb-eval-1","permission_mode":"always-proceed"}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":0,"state":"DONE","step_type":"user_input"}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"D:\\Temp\\kb-eval-1\\.agents\\skills\\ccnu-kb-cli\\SKILL.md"}}}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"D:\\Temp\\kb-eval-1\\.agents\\skills\\ccnu-kb-cli\\SKILL.md"},"output":"127 lines, 8790 bytes"}}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"kbctl ready"}}}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":3,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"kbctl ready"},"output":"Command exited with code 0.\n\nCommand output:\n{\"ok\":true,\"command\":\"ready\"}\n"}}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":4,"state":"ACTIVE","step_type":"agent_response","text_delta":"所有依赖"}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":4,"state":"DONE","step_type":"agent_response","text_delta":"均已就绪。\n"}}`,
			`{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"所有依赖均已就绪。\n"}}`,
		}, "\n")

		tr := ParseTrace("agy", stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if tr.ParseError || tr.RunnerError != "" {
			t.Fatalf("unexpected error: parse=%v runner=%q", tr.ParseError, tr.RunnerError)
		}
		if !tr.SkillLoaded {
			t.Fatalf("expected SkillLoaded=true")
		}
		if len(tr.CLICalls) != 1 {
			t.Fatalf("expected 1 deduplicated CLI call, got %d (%+v)", len(tr.CLICalls), tr.CLICalls)
		}
		if tr.CLICalls[0].Command != "kbctl ready" || tr.CLICalls[0].ExitCode == nil || *tr.CLICalls[0].ExitCode != 0 {
			t.Fatalf("unexpected CLI call: %+v", tr.CLICalls[0])
		}
		if !strings.Contains(tr.CLICalls[0].Stdout, `"command":"ready"`) {
			t.Fatalf("missing command stdout: %q", tr.CLICalls[0].Stdout)
		}
		if tr.FinalOutput != "所有依赖均已就绪。" {
			t.Fatalf("unexpected FinalOutput: %q", tr.FinalOutput)
		}
	})

	t.Run("negative_case_text_deltas_and_result_response", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"event":"init","conversation_id":"conv-2","init":{"cwd":"D:\\Temp\\kb-eval-2","permission_mode":"request-review"}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":2,"state":"ACTIVE","step_type":"agent_response","text_delta":"武汉大学"}}`,
			`{"event":"step_update","step_update":{"conversation_id":"conv-2","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"转专业政策如下。"}}`,
			`{"event":"result","result":{"conversation_id":"conv-2","status":"SUCCESS","response":"武汉大学转专业政策如下。\n"}}`,
		}, "\n")

		tr := ParseTrace("agy", stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if tr.SkillLoaded || len(tr.CLICalls) != 0 || tr.RunnerError != "" {
			t.Fatalf("unexpected trace: %+v", tr)
		}
		if tr.FinalOutput != "武汉大学转专业政策如下。" {
			t.Fatalf("unexpected FinalOutput: %q", tr.FinalOutput)
		}
		res := EvaluateCase(TestCase{ID: "nc-01", ShouldTrigger: false}, tr, "ccnu-kb-cli")
		if !res.Passed {
			t.Fatalf("expected negative case to pass, got %+v", res)
		}
	})

	t.Run("partial_text_delta_preserved_without_result_event", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"第一段"}}`,
			`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"最终"}}`,
			`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"回答"}}`,
		}, "\n")
		tr := ParseTrace("agy", stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if tr.FinalOutput != "最终回答" {
			t.Fatalf("expected latest agent_response step text, got %q", tr.FinalOutput)
		}
	})

	t.Run("headless_denied_read_file_and_command", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			stream string
		}{
			{
				name: "read_file_error_state",
				stream: strings.Join([]string{
					`{"event":"init","conversation_id":"c1","init":{"permission_mode":"request-review"}}`,
					`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"D:\\Code\\ccnu-kb-CLI\\skills\\ccnu-kb-cli\\SKILL.md"}}}}`,
					`{"event":"step_update","step_update":{"step_index":2,"state":"ERROR","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"D:\\Code\\ccnu-kb-CLI\\skills\\ccnu-kb-cli\\SKILL.md"},"error":{"type":"TOOL_ERROR","message":"user denied permission"}}}}`,
					`{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"read_file","display_name":"ReadFile"}]}}`,
				}, "\n"),
			},
			{
				name: "read_file_done_without_output_but_denied_in_result",
				stream: strings.Join([]string{
					`{"event":"init","conversation_id":"c2","init":{"permission_mode":"request-review"}}`,
					`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"D:\\Code\\ccnu-kb-CLI\\skills\\ccnu-kb-cli\\SKILL.md"}}}}`,
					`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"D:\\Code\\ccnu-kb-CLI\\skills\\ccnu-kb-cli\\SKILL.md"}}}}`,
					`{"event":"result","result":{"status":"SUCCESS","response":"","denied_actions":[{"action":"read_file","display_name":"ReadFile"}]}}`,
				}, "\n"),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr := ParseTrace("agy", tc.stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
				if tr.SkillLoaded {
					t.Fatalf("denied read_file must not mark SkillLoaded=true: %+v", tr)
				}
				if tr.ParseError {
					t.Fatalf("denied_actions should be runner_error, not parse_error")
				}
				if !strings.Contains(tr.RunnerError, "permission denied") || !strings.Contains(tr.RunnerError, "--agy-skip-permissions") {
					t.Fatalf("expected actionable permission denied RunnerError, got %q", tr.RunnerError)
				}
				res := EvaluateCase(TestCase{ID: "hp-01", ShouldTrigger: true}, tr, "ccnu-kb-cli")
				if res.Status != "error" || res.FailureType != "runner_error" {
					t.Fatalf("unexpected evaluation result: %+v", res)
				}
			})
		}
	})

	t.Run("command_nonzero_exit_and_structured_error", func(t *testing.T) {
		stream := strings.Join([]string{
			`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"kbctl ready"}}}}`,
			`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"kbctl ready"},"output":"Command exited with code 3.\n\nCommand output:\n{\"ok\":false,\"error\":{\"type\":\"service_unavailable\",\"message\":\"down\"}}\n"}}}`,
			`{"event":"result","result":{"status":"SUCCESS","response":"服务不可用"}}`,
		}, "\n")
		tr := ParseTrace("agy", stream, "", "ccnu-kb-cli", "skills/ccnu-kb-cli/SKILL.md")
		if len(tr.CLICalls) != 1 || tr.CLICalls[0].ExitCode == nil || *tr.CLICalls[0].ExitCode != 3 {
			t.Fatalf("unexpected CLI calls: %+v", tr.CLICalls)
		}
		if got := commandFailure(tr.CLICalls[0]); got != "service_unavailable" {
			t.Fatalf("commandFailure = %q, want service_unavailable", got)
		}
	})

	t.Run("replay_reparses_archived_unparsed_agy_trace", func(t *testing.T) {
		dir := t.TempDir()
		raw := strings.Join([]string{
			`{"event":"init","conversation_id":"c3","init":{"cwd":"D:\\Temp\\x"}}`,
			`{"event":"result","result":{"status":"SUCCESS","response":"来自归档的回复\n"}}`,
			`warning: --mode auto is not available`,
		}, "\n")
		if err := saveTraceFile(dir, "nc-01", Trace{Runner: "agy", RunnerExitCode: 0, CLICalls: []CLICall{}, RawTrace: raw}); err != nil {
			t.Fatal(err)
		}
		cfg := Config{Runner: "replay", WorkDir: dir, TracesDir: dir, SkillName: "ccnu-kb-cli", SkillPath: "skills/ccnu-kb-cli/SKILL.md", Timeout: time.Second}
		got := executeCase(t.Context(), cfg, TestCase{ID: "nc-01"})
		if got.FinalOutput != "来自归档的回复" || got.RunnerError != "" {
			t.Fatalf("expected reparsed agy replay trace, got %+v", got)
		}
	})
}
