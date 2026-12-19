package driver

import (
	"strings"
	"testing"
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
