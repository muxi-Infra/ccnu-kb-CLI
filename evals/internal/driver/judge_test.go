package driver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseJudgeResponse(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		wantVerdict string
		wantErr     bool
		errSubstr   string
	}{
		{
			name:        "valid_raw_pass",
			raw:         `{"reasoning":"忠实度、完整性和异常处理均通过。","verdict":"PASS"}`,
			wantVerdict: "PASS",
		},
		{
			name:        "valid_raw_fail_lowercase_normalized",
			raw:         `{"reasoning":"工具报错但回复编造了具体数字。","verdict":"fail"}`,
			wantVerdict: "FAIL",
		},
		{
			name:        "valid_markdown_json_fence",
			raw:         "```json\n{\n  \"reasoning\": \"所有信息均来自 tool_output。\",\n  \"verdict\": \"PASS\"\n}\n```",
			wantVerdict: "PASS",
		},
		{
			name:        "valid_plain_code_fence_with_prefix_prose",
			raw:         "以下是评审结果：\n```\n{\"reasoning\":\"符合拒绝追问要求。\",\"verdict\":\"PASS\"}\n```",
			wantVerdict: "PASS",
		},
		{
			name:        "valid_prose_with_braces_before_json",
			raw:         "{tool_output} 与 {\"id\":\"DOC-1\"} 核验结果如下：\n{\"reasoning\":\"包含 { 与 } 字符但结构平衡。\",\"verdict\":\"PASS\"}\n以上。",
			wantVerdict: "PASS",
		},
		{
			name:        "valid_multiple_fences_picks_judge_json",
			raw:         "参考片段：\n```\n{tool_output}\n```\n最终判定：\n```json\n{\"reasoning\":\"忠实无误。\",\"verdict\":\"FAIL\"}\n```",
			wantVerdict: "FAIL",
		},
		{
			name:      "reject_verdict_before_reasoning",
			raw:       `{"verdict":"PASS","reasoning":"顺序颠倒。"}`,
			wantErr:   true,
			errSubstr: `"reasoning" before "verdict"`,
		},
		{
			name:      "reject_missing_reasoning",
			raw:       `{"verdict":"PASS"}`,
			wantErr:   true,
			errSubstr: "reasoning",
		},
		{
			name:      "reject_empty_reasoning",
			raw:       `{"reasoning":"   ","verdict":"PASS"}`,
			wantErr:   true,
			errSubstr: "empty",
		},
		{
			name:      "reject_invalid_verdict",
			raw:       `{"reasoning":"不确定","verdict":"PARTIAL"}`,
			wantErr:   true,
			errSubstr: "PASS or FAIL",
		},
		{
			name:      "reject_malformed_json",
			raw:       `{"reasoning":"broken`,
			wantErr:   true,
			errSubstr: "invalid judge JSON",
		},
		{
			name:      "reject_empty_string",
			raw:       "   ",
			wantErr:   true,
			errSubstr: "empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reasoning, verdict, err := ParseJudgeResponse(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil (verdict=%q)", tt.errSubstr, verdict)
				}
				if tt.errSubstr != "" && !strings.Contains(err.Error(), tt.errSubstr) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tt.errSubstr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if verdict != tt.wantVerdict || strings.TrimSpace(reasoning) == "" {
				t.Fatalf("got reasoning=%q verdict=%q, want verdict=%q", reasoning, verdict, tt.wantVerdict)
			}
		})
	}
}

func TestBuildToolOutputMultiCallAndTruncation(t *testing.T) {
	// Empty / clarify case (ec-01 / ec-05)
	emptyOut := BuildToolOutput(Trace{
		CLICalls: []CLICall{
			{Command: `kbctl search --help`, ExitCode: intPtr(0), Stdout: "help text"},
		},
	})
	if !strings.Contains(emptyOut, "未执行任何 kbctl 业务命令") {
		t.Fatalf("unexpected empty tool output: %q", emptyOut)
	}

	// Multiple business calls with stdout + stderr and truncation marker
	longBody := strings.Repeat("华", maxToolOutputPerStreamRunes+500)
	multiOut := BuildToolOutput(Trace{
		CLICalls: []CLICall{
			{Command: `kbctl search "转专业" --audience 本科生`, ExitCode: intPtr(0), Stdout: `{"ok":true,"data":{"items":[{"id":"DOC-1"}]}}`},
			{Command: `kbctl record DOC-1`, ExitCode: intPtr(0), Stdout: longBody, Stderr: `{"warn":"test"}`},
		},
	})
	if !strings.Contains(multiOut, "[调用 #1]") || !strings.Contains(multiOut, "[调用 #2]") {
		t.Fatalf("expected both kbctl calls in tool_output: %s", truncateStr(multiOut, 300))
	}
	if !strings.Contains(multiOut, "已截断") {
		t.Fatalf("expected explicit truncation marker in long tool_output")
	}
}

func TestJudgeSubprocessIsolationFlags(t *testing.T) {
	bin, args, err := judgeSubprocessCommand("codex", "o4-mini", "/tmp/empty", "/tmp/schema.json", "/tmp/out.txt")
	if err != nil || bin != "codex" {
		t.Fatalf("codex judge cmd failed: %v", err)
	}
	for _, want := range []string{"exec", "-s", "read-only", "--ephemeral", "--output-schema", "/tmp/schema.json", "-o", "/tmp/out.txt", "-m", "o4-mini", "-"} {
		if !slices.Contains(args, want) {
			t.Errorf("codex judge args missing %q: %v", want, args)
		}
	}

	bin, args, err = judgeSubprocessCommand("claude", "sonnet", "/tmp/empty", "", "")
	if err != nil || bin != "claude" || !slices.Contains(args, "--tools") {
		t.Fatalf("claude judge cmd unexpected: %q %v %v", bin, args, err)
	}

	bin, args, err = judgeSubprocessCommand("agy", "gemini-4-carbon-medium", "/tmp/empty", "/tmp/schema.json", "")
	if err != nil || bin != "agy" {
		t.Fatalf("agy judge cmd failed: %v", err)
	}
	for _, want := range []string{"--input-format", "stream-json", "--output-format", "--disable-slash-commands", "--sandbox", "--print=", "--json-schema", "/tmp/schema.json", "--model", "gemini-4-carbon-medium"} {
		if !slices.Contains(args, want) {
			t.Errorf("agy judge args missing %q: %v", want, args)
		}
	}
}

func TestResolveJudgeEnvFallback(t *testing.T) {
	t.Setenv("JUDGE_BASE_URL", "")
	t.Setenv("JUDGE_API_KEY", "")
	t.Setenv("JUDGE_MODEL", "")
	t.Setenv("OPENAI_BASE_URL", "https://fallback.example/v1")
	t.Setenv("OPENAI_API_KEY", "secret-openai-key")
	t.Setenv("OPENAI_MODEL", "fallback-model")

	cfg := Config{JudgeRunner: "openai", DatasetPath: "../../dataset_cli_spec.jsonl"}
	info, err := ResolveJudgeConfig(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if info.BaseURL != "https://fallback.example/v1" || info.BaseURLSource != "OPENAI_BASE_URL" {
		t.Errorf("unexpected base url resolution: %+v", info)
	}
	if !info.APIKeySet || info.APIKeySource != "OPENAI_API_KEY" || cfg.JudgeAPIKey != "secret-openai-key" {
		t.Errorf("unexpected api key resolution: %+v", info)
	}
	if info.Model != "fallback-model" || info.ModelSource != "OPENAI_MODEL" {
		t.Errorf("unexpected model resolution: %+v", info)
	}

	// JUDGE_* takes precedence over OPENAI_*.
	t.Setenv("JUDGE_BASE_URL", "https://judge.example/v1")
	t.Setenv("JUDGE_API_KEY", "secret-judge-key")
	t.Setenv("JUDGE_MODEL", "judge-model")
	cfg2 := Config{JudgeRunner: "auto", DatasetPath: "../../dataset_cli_spec.jsonl"}
	info2, err := ResolveJudgeConfig(&cfg2)
	if err != nil {
		t.Fatal(err)
	}
	if info2.Runner != "openai" || info2.BaseURLSource != "JUDGE_BASE_URL" || info2.APIKeySource != "JUDGE_API_KEY" || info2.ModelSource != "JUDGE_MODEL" {
		t.Errorf("JUDGE_* precedence failed: %+v", info2)
	}
}

func TestTwoLayerBatchWithMockOpenAIJudge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			return
		}
		prompt := body.Messages[0].Content
		switch {
		case strings.Contains(prompt, "不包含“博士”和“留学生”"):
			// ec-01: judge PASS with markdown fence
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"`+"```json\\n{\\\"reasoning\\\":\\\"tool_output 为空属正常，助手准确拒绝并引导补充正向词。\\\",\\\"verdict\\\":\\\"PASS\\\"}\\n```"+`"}}]}`)
		case strings.Contains(prompt, "接口刚刚报了 503"):
			// hp-09: judge returns invalid JSON -> judge_error (NOT business FAIL)
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"not valid json at all"}}]}`)
		default:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"{\"reasoning\":\"编造了版本信息。\",\"verdict\":\"FAIL\"}"}}]}`)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	tracesDir := filepath.Join(root, "traces")
	if err := saveTraceFile(tracesDir, "ec-01", Trace{
		Runner:      "codex",
		SkillLoaded: true,
		FinalOutput: "kbctl 不支持仅凭排除词检索，请补充一个正向关键词。",
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveTraceFile(tracesDir, "hp-09", Trace{
		Runner:      "codex",
		SkillLoaded: true,
		CLICalls:    []CLICall{{Command: "kbctl ready", ExitCode: intPtr(0), Stdout: `{"ok":true,"data":{"ok":true}}`}},
		FinalOutput: "后端依赖均已就绪。",
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveTraceFile(tracesDir, "nc-01", Trace{
		Runner:      "codex",
		SkillLoaded: false,
		FinalOutput: "这是武汉大学转专业政策。",
	}); err != nil {
		t.Fatal(err)
	}

	cfg := Config{
		Runner:          "replay",
		RunsDir:         filepath.Join(root, "runs"),
		RunID:           "judge-test",
		DatasetPath:     "../../dataset_cli_spec.jsonl",
		TracesDir:       tracesDir,
		OnlyIDs:         "hp-09,ec-01,nc-01",
		Concurrency:     1,
		SkillName:       "ccnu-kb-cli",
		SkipJudge:       false,
		JudgeRunner:     "openai",
		JudgeBaseURL:    srv.URL,
		JudgeAPIKey:     "mock-key",
		JudgeModel:      "mock-judge",
		JudgePromptPath: "../../judge_prompt.md",
	}

	err := Run(t.Context(), cfg)
	// hp-09 hit judge_error, so Run reports 1 execution error (not business FAIL).
	if err == nil || !strings.Contains(err.Error(), "1 execution errors") {
		t.Fatalf("expected 1 execution error from judge_error, got %v", err)
	}

	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	rows := readResults(t, dir)
	if len(rows) != 3 {
		t.Fatalf("expected 3 results, got %d", len(rows))
	}
	byID := map[string]EvalResult{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if !byID["ec-01"].Passed || byID["ec-01"].JudgeCheck == nil || byID["ec-01"].JudgeCheck.Verdict != "PASS" {
		t.Errorf("ec-01 should PASS both layers: %+v", byID["ec-01"])
	}
	if !byID["nc-01"].Passed || byID["nc-01"].JudgeCheck == nil || byID["nc-01"].JudgeCheck.Status != "skipped" {
		t.Errorf("nc-01 should PASS and skip judge: %+v", byID["nc-01"])
	}
	if byID["hp-09"].Status != "error" || byID["hp-09"].FailureType != "judge_error" || byID["hp-09"].JudgeCheck.Status != "error" {
		t.Errorf("hp-09 should record judge_error: %+v", byID["hp-09"])
	}

	s := readJSON[summary](t, filepath.Join(dir, "summary.json"))
	if s.TriggerPassed != 3 || s.CLIPassed != 3 || s.JudgePassed != 1 || s.JudgeFailed != 0 || s.JudgeErrors != 1 || s.JudgeSkipped != 1 {
		t.Fatalf("unexpected two-layer summary metrics: %+v", s)
	}
}

func TestJudgeParseErrorRedactsSecretsAndSkipJudgeCleansManifest(t *testing.T) {
	const secretKey = "sk-judge-super-secret-999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Malformed judge output echoing back the secret key and a Bearer token.
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"invalid json leaking %s and Bearer tok_abc123"}}]}`, secretKey)
	}))
	defer srv.Close()

	cfg := Config{
		JudgeRunner:  "openai",
		JudgeBaseURL: srv.URL,
		JudgeAPIKey:  secretKey,
		JudgeModel:   "mock",
	}
	jr := runJudge(t.Context(), cfg, "{{input}} {{tool_output}} {{final_answer}} {{grading_criteria}}", TestCase{Input: "q"}, "", "ans")
	if jr.Status != "error" || jr.FailureType != "judge_error" {
		t.Fatalf("expected judge_error, got %+v", jr)
	}
	if strings.Contains(jr.Reason, secretKey) || strings.Contains(jr.Reason, "tok_abc123") {
		t.Fatalf("secret leaked in judge_error reason: %q", jr.Reason)
	}

	// Verify --skip-judge clears JudgeRunner/JudgeModel and ignores judge flags on --resume.
	skipCfg := replayConfig(t)
	skipCfg.OnlyIDs = "hp-09"
	skipCfg.SkipJudge = true
	skipCfg.JudgeRunner = "auto"
	skipCfg.JudgeModel = "unused-model"
	skipCfg.JudgeBaseURL = "https://judge1.example/v1"
	skipCfg.JudgeTimeout = 30_000_000_000
	if err := saveTraceFile(skipCfg.TracesDir, "hp-09", Trace{
		Runner:      "codex",
		SkillLoaded: true,
		CLICalls:    []CLICall{{Command: "kbctl ready", ExitCode: intPtr(0)}},
		FinalOutput: "all ready",
	}); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), skipCfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(skipCfg.RunsDir, skipCfg.RunID)
	s := readJSON[summary](t, filepath.Join(dir, "summary.json"))
	if s.JudgeRunner != "" || s.JudgeModel != "" {
		t.Fatalf("--skip-judge summary retained judge fields: %+v", s)
	}
	// Resuming with different JudgeTimeout / JudgeBaseURL under --skip-judge must not mismatch config.json.
	skipCfg.Resume = true
	skipCfg.JudgeBaseURL = "https://judge2.example/v1"
	skipCfg.JudgeTimeout = 90_000_000_000
	if err := Run(t.Context(), skipCfg); err != nil {
		t.Fatalf("resume under --skip-judge failed on unrelated judge options: %v", err)
	}
}
