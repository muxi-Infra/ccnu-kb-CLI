package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"ccnu-kb-cli/internal/evalrun"
)

const judgeJSONSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["reasoning", "verdict"],
  "properties": {
    "reasoning": {
      "type": "string",
      "description": "逐项核验忠实度、完整切题、边界与异常处理，引用具体证据说明为何通过或失败。"
    },
    "verdict": {
      "type": "string",
      "enum": ["PASS", "FAIL"]
    }
  }
}`

// JudgeEnvResolution records where judge settings were read from (without exposing secret values).
type JudgeEnvResolution struct {
	Runner        string
	RunnerSource  string
	Model         string
	ModelSource   string
	BaseURL       string
	BaseURLSource string
	APIKeySet     bool
	APIKeySource  string
}

// ResolveJudgeConfig resolves judge runner, model, and OpenAI-compatible env vars
// without mutating or overwriting process environment variables.
func ResolveJudgeConfig(cfg *Config) (JudgeEnvResolution, error) {
	var res JudgeEnvResolution
	if cfg.SkipJudge {
		return res, nil
	}

	// Read JUDGE_* first, falling back to OPENAI_* without modifying env vars.
	if v := strings.TrimSpace(cfg.JudgeBaseURL); v != "" {
		res.BaseURL, res.BaseURLSource = v, "--judge-base-url"
	} else if v := strings.TrimSpace(os.Getenv("JUDGE_BASE_URL")); v != "" {
		res.BaseURL, res.BaseURLSource = v, "JUDGE_BASE_URL"
	} else if v := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); v != "" {
		res.BaseURL, res.BaseURLSource = v, "OPENAI_BASE_URL"
	} else {
		res.BaseURL, res.BaseURLSource = "https://api.openai.com/v1", "default"
	}
	cfg.JudgeBaseURL = res.BaseURL

	if v := strings.TrimSpace(cfg.JudgeAPIKey); v != "" {
		res.APIKeySet, res.APIKeySource = true, "--judge-api-key"
	} else if v := strings.TrimSpace(os.Getenv("JUDGE_API_KEY")); v != "" {
		cfg.JudgeAPIKey = v
		res.APIKeySet, res.APIKeySource = true, "JUDGE_API_KEY"
	} else if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
		cfg.JudgeAPIKey = v
		res.APIKeySet, res.APIKeySource = true, "OPENAI_API_KEY"
	} else {
		res.APIKeySet, res.APIKeySource = false, "UNSET"
	}

	rawRunner := strings.ToLower(strings.TrimSpace(cfg.JudgeRunner))
	switch rawRunner {
	case "codex", "claude", "agy", "openai":
		res.Runner = rawRunner
		res.RunnerSource = "--judge-runner"
	case "", "auto":
		runner, source, err := autoSelectJudgeRunner(cfg.Runner, res.APIKeySource)
		if err != nil {
			return res, err
		}
		res.Runner = runner
		res.RunnerSource = source
	default:
		return res, fmt.Errorf("unsupported --judge-runner %q (expected auto|codex|claude|agy|openai)", cfg.JudgeRunner)
	}
	cfg.JudgeRunner = res.Runner

	if res.Runner == "openai" && strings.TrimSpace(cfg.JudgeAPIKey) == "" {
		return res, errors.New("--judge-runner openai requires JUDGE_API_KEY (or fallback OPENAI_API_KEY / --judge-api-key); alternatively pass --judge-runner codex|agy|claude or --skip-judge")
	}
	if res.Runner == "codex" || res.Runner == "claude" || res.Runner == "agy" {
		if _, err := exec.LookPath(res.Runner); err != nil {
			return res, fmt.Errorf("--judge-runner %s not found on PATH: %w (or pass --skip-judge)", res.Runner, err)
		}
	}

	if v := strings.TrimSpace(cfg.JudgeModel); v != "" {
		res.Model, res.ModelSource = v, "--judge-model"
	} else if v := strings.TrimSpace(os.Getenv("JUDGE_MODEL")); v != "" {
		res.Model, res.ModelSource = v, "JUDGE_MODEL"
	} else if res.Runner == "openai" {
		if v := strings.TrimSpace(os.Getenv("OPENAI_MODEL")); v != "" {
			res.Model, res.ModelSource = v, "OPENAI_MODEL"
		} else {
			res.Model, res.ModelSource = "gpt-4o-mini", "default"
		}
	} else {
		res.Model, res.ModelSource = "", res.Runner+" default"
	}
	cfg.JudgeModel = res.Model

	if cfg.JudgeTimeout <= 0 {
		cfg.JudgeTimeout = 120 * time.Second
	}
	if strings.TrimSpace(cfg.JudgePromptPath) == "" {
		cfg.JudgePromptPath = filepath.Join(filepath.Dir(cfg.DatasetPath), "judge_prompt.md")
	}

	return res, nil
}

func autoSelectJudgeRunner(mainRunner, apiKeySource string) (string, string, error) {
	// If user explicitly provided JUDGE_API_KEY (or --judge-api-key), honor openai HTTP judge.
	if apiKeySource == "JUDGE_API_KEY" || apiKeySource == "--judge-api-key" {
		return "openai", "auto(" + apiKeySource + ")", nil
	}
	// Prefer a local CLI runner (favoring a different CLI for cross-judging when available).
	candidates := []string{"codex", "claude", "agy"}
	if mainRunner == "codex" {
		candidates = []string{"agy", "claude", "codex"}
	} else if mainRunner == "agy" {
		candidates = []string{"codex", "claude", "agy"}
	}
	for _, bin := range candidates {
		if _, err := exec.LookPath(bin); err == nil {
			return bin, "auto(PATH)", nil
		}
	}
	if apiKeySource == "OPENAI_API_KEY" {
		return "openai", "auto(OPENAI_API_KEY)", nil
	}
	return "", "", errors.New("auto judge runner detection failed: install codex/claude/agy on PATH, set JUDGE_API_KEY (or OPENAI_API_KEY) for --judge-runner openai, or pass --skip-judge")
}

// PrintJudgeEnvSummary prints judge configuration and env var resolution without ever printing secret keys.
func PrintJudgeEnvSummary(cfg Config, info JudgeEnvResolution) {
	if cfg.SkipJudge {
		fmt.Println("[judge] disabled (--skip-judge)")
		return
	}
	modelLabel := info.Model
	if modelLabel == "" {
		modelLabel = "(runner default)"
	}
	fmt.Printf("[judge] runner=%s (%s) model=%s (%s) prompt=%s\n",
		info.Runner, info.RunnerSource, modelLabel, info.ModelSource, cfg.JudgePromptPath)
	if info.Runner == "openai" {
		keyState := "UNSET"
		if info.APIKeySet {
			keyState = "SET"
		}
		fmt.Printf("[judge] env vars: JUDGE_BASE_URL/OPENAI_BASE_URL -> %s (%s) | JUDGE_API_KEY/OPENAI_API_KEY -> %s (%s) | JUDGE_MODEL/OPENAI_MODEL -> %s (%s)\n",
			info.BaseURL, info.BaseURLSource, keyState, info.APIKeySource, modelLabel, info.ModelSource)
	} else {
		fmt.Println("[judge] env vars (optional for --judge-runner openai): JUDGE_BASE_URL / JUDGE_API_KEY / JUDGE_MODEL (fallback: OPENAI_BASE_URL / OPENAI_API_KEY / OPENAI_MODEL)")
	}
}

// RenderJudgePrompt fills the 4 placeholders in evals/judge_prompt.md.
func RenderJudgePrompt(template string, tc TestCase, toolOutput, finalAnswer string) string {
	criteria := ""
	if tc.GradingCriteria != nil {
		criteria = strings.TrimSpace(*tc.GradingCriteria)
	}
	if criteria == "" {
		criteria = "核验最终回复是否严格忠实于工具输出、完整回答用户问题并妥善处理异常与边界情况。"
	}
	if strings.TrimSpace(toolOutput) == "" {
		toolOutput = "(未执行任何 kbctl 业务命令，无工具输出)"
	}
	repl := strings.NewReplacer(
		"{{input}}", tc.Input,
		"{{grading_criteria}}", criteria,
		"{{tool_output}}", toolOutput,
		"{{final_answer}}", finalAnswer,
	)
	return repl.Replace(template)
}

// ParseJudgeResponse extracts and validates the judge JSON payload.
// Supports stripping ```json ... ``` markdown fences and verifies:
//  1. Valid JSON object
//  2. "reasoning" appears before "verdict"
//  3. Non-empty "reasoning" string
//  4. "verdict" is strictly "PASS" or "FAIL" (case-insensitive normalized)
func ParseJudgeResponse(raw string) (reasoning string, verdict string, err error) {
	cleaned := extractJudgeJSON(raw)
	if cleaned == "" {
		return "", "", errors.New("empty judge response")
	}

	// Verify JSON object structure and key order ("reasoning" must precede "verdict").
	dec := json.NewDecoder(strings.NewReader(cleaned))
	tok, err := dec.Token()
	if err != nil {
		return "", "", fmt.Errorf("invalid judge JSON: %w", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return "", "", fmt.Errorf("expected JSON object, got %v", tok)
	}

	var keys []string
	var seenReasoning, seenVerdict bool
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", "", fmt.Errorf("invalid judge JSON key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return "", "", errors.New("non-string JSON key")
		}
		keys = append(keys, key)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return "", "", fmt.Errorf("invalid judge JSON value for %q: %w", key, err)
		}
		switch key {
		case "reasoning":
			if err := json.Unmarshal(val, &reasoning); err != nil {
				return "", "", fmt.Errorf("judge reasoning must be string: %w", err)
			}
			seenReasoning = true
		case "verdict":
			if err := json.Unmarshal(val, &verdict); err != nil {
				return "", "", fmt.Errorf("judge verdict must be string: %w", err)
			}
			seenVerdict = true
		}
	}
	// Consume closing '}' and ensure no trailing junk.
	if _, err := dec.Token(); err != nil {
		return "", "", fmt.Errorf("unclosed judge JSON object: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return "", "", errors.New("unexpected trailing tokens after judge JSON object")
	}

	if !seenReasoning {
		return "", "", errors.New(`judge JSON missing required field "reasoning"`)
	}
	if !seenVerdict {
		return "", "", errors.New(`judge JSON missing required field "verdict"`)
	}

	rIdx, vIdx := -1, -1
	for i, k := range keys {
		if k == "reasoning" && rIdx == -1 {
			rIdx = i
		}
		if k == "verdict" && vIdx == -1 {
			vIdx = i
		}
	}
	if rIdx > vIdx {
		return "", "", errors.New(`judge JSON must output "reasoning" before "verdict"`)
	}

	reasoning = strings.TrimSpace(reasoning)
	if reasoning == "" {
		return "", "", errors.New(`judge "reasoning" cannot be empty`)
	}

	verdict = strings.ToUpper(strings.TrimSpace(verdict))
	if verdict != "PASS" && verdict != "FAIL" {
		return "", "", fmt.Errorf(`judge "verdict" must be PASS or FAIL, got %q`, verdict)
	}
	return reasoning, verdict, nil
}

// extractJudgeJSON strips optional markdown code fences (```json ... ```) and extracts
// the balanced JSON object even if incidental prose (including `{...}` placeholders)
// appears around it.
func extractJudgeJSON(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// 1. Prefer fenced code blocks (scan all blocks, preferring the last valid JSON object).
	var fencedBlocks []string
	rem := s
	for {
		start := strings.Index(rem, "```")
		if start < 0 {
			break
		}
		afterOpen := rem[start+3:]
		if nl := strings.IndexByte(afterOpen, '\n'); nl >= 0 {
			afterOpen = afterOpen[nl+1:]
		} else if strings.HasPrefix(strings.ToLower(afterOpen), "json") {
			afterOpen = afterOpen[4:]
		}
		end := strings.Index(afterOpen, "```")
		if end < 0 {
			break
		}
		if candidate := strings.TrimSpace(afterOpen[:end]); candidate != "" {
			fencedBlocks = append(fencedBlocks, candidate)
		}
		rem = afterOpen[end+3:]
	}
	for i := len(fencedBlocks) - 1; i >= 0; i-- {
		if obj, ok := findBestJSONObject(fencedBlocks[i]); ok {
			return obj
		}
	}
	if len(fencedBlocks) > 0 {
		return fencedBlocks[len(fencedBlocks)-1]
	}

	// 2. Scan raw text for balanced JSON objects using encoding/json's lexer.
	if obj, ok := findBestJSONObject(s); ok {
		return obj
	}
	return s
}

func findBestJSONObject(s string) (string, bool) {
	var lastValidObj string
	var lastJudgeObj string
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		var rawObj json.RawMessage
		if err := dec.Decode(&rawObj); err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(rawObj))
		if !strings.HasPrefix(trimmed, "{") {
			continue
		}
		lastValidObj = trimmed
		var probe map[string]json.RawMessage
		if json.Unmarshal(rawObj, &probe) == nil {
			if _, hasR := probe["reasoning"]; hasR {
				lastJudgeObj = trimmed
			} else if _, hasV := probe["verdict"]; hasV {
				lastJudgeObj = trimmed
			}
		}
		if offset := int(dec.InputOffset()); offset > 1 {
			i += offset - 1
		}
	}
	if lastJudgeObj != "" {
		return lastJudgeObj, true
	}
	if lastValidObj != "" {
		return lastValidObj, true
	}
	return "", false
}

func runJudge(parent context.Context, cfg Config, promptTemplate string, tc TestCase, toolOutput, finalAnswer string) JudgeResult {
	start := time.Now()
	jr := JudgeResult{
		JudgeRunner: cfg.JudgeRunner,
		JudgeModel:  cfg.JudgeModel,
	}
	timeout := cfg.JudgeTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	prompt := RenderJudgePrompt(promptTemplate, tc, toolOutput, finalAnswer)

	var rawResp string
	var err error
	switch cfg.JudgeRunner {
	case "openai":
		rawResp, err = callOpenAIJudge(ctx, cfg, prompt)
	case "codex", "claude", "agy":
		rawResp, err = callLocalAgentJudge(ctx, cfg, prompt)
	default:
		err = fmt.Errorf("unsupported judge runner %q", cfg.JudgeRunner)
	}
	jr.DurationMs = time.Since(start).Milliseconds()

	if err != nil {
		jr.Status = "error"
		jr.FailureType = "judge_error"
		jr.Reason = redactSecret(redactSecret(err.Error(), cfg.JudgeAPIKey), cfg.OpenAIAPIKey)
		return jr
	}

	reasoning, verdict, parseErr := ParseJudgeResponse(rawResp)
	if parseErr != nil {
		jr.Status = "error"
		jr.FailureType = "judge_error"
		safeErr := redactSecret(redactSecret(parseErr.Error(), cfg.JudgeAPIKey), cfg.OpenAIAPIKey)
		safeRaw := redactSecret(redactSecret(strings.TrimSpace(rawResp), cfg.JudgeAPIKey), cfg.OpenAIAPIKey)
		jr.Reason = fmt.Sprintf("%s (raw: %s)", safeErr, truncateStr(safeRaw, 240))
		return jr
	}

	jr.Reasoning = reasoning
	jr.Verdict = verdict
	if verdict == "PASS" {
		jr.Status = "passed"
		jr.Passed = true
		jr.Reason = "judge verdict PASS"
	} else {
		jr.Status = "failed"
		jr.Passed = false
		jr.FailureType = "judge_fail"
		jr.Reason = "judge verdict FAIL"
	}
	return jr
}

func callOpenAIJudge(ctx context.Context, cfg Config, prompt string) (string, error) {
	endpoint := strings.TrimRight(cfg.JudgeBaseURL, "/") + "/chat/completions"
	model := cfg.JudgeModel
	if model == "" {
		model = "gpt-4o-mini"
	}

	doRequest := func(withJSONFormat bool) (string, int, error) {
		payload := map[string]any{
			"model":       model,
			"temperature": 0,
			"messages": []map[string]string{
				{"role": "user", "content": prompt},
			},
		}
		if withJSONFormat {
			payload["response_format"] = map[string]string{"type": "json_object"}
		}
		reqBytes, err := json.Marshal(payload)
		if err != nil {
			return "", 0, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBytes))
		if err != nil {
			return "", 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+cfg.JudgeAPIKey)

		client := &http.Client{Timeout: cfg.JudgeTimeout}
		resp, err := client.Do(req)
		if err != nil {
			return "", 0, fmt.Errorf("judge HTTP request failed: %w", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", resp.StatusCode, fmt.Errorf("read judge HTTP response: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return string(body), resp.StatusCode, fmt.Errorf("judge HTTP %d: %s", resp.StatusCode, truncateStr(string(body), 300))
		}
		var parsed chatCompletionResp
		if err := json.Unmarshal(body, &parsed); err != nil {
			return "", resp.StatusCode, fmt.Errorf("decode judge HTTP response: %w", err)
		}
		if parsed.Error != nil {
			return "", resp.StatusCode, errors.New(parsed.Error.Message)
		}
		if len(parsed.Choices) == 0 {
			return "", resp.StatusCode, errors.New("judge returned empty choices")
		}
		return anyToString(parsed.Choices[0].Message.Content), resp.StatusCode, nil
	}

	content, status, err := doRequest(true)
	if err != nil && status == http.StatusBadRequest && strings.Contains(strings.ToLower(content), "response_format") {
		content, _, err = doRequest(false)
	}
	return content, err
}

// judgeSubprocessCommand builds isolated CLI arguments for local agent judges.
// Prompt is always delivered via stdin (to avoid Windows command-line length limits).
func judgeSubprocessCommand(runner, model, workDir, schemaPath, outFile string) (string, []string, error) {
	switch runner {
	case "codex":
		args := []string{
			"exec",
			"--json",
			"--ephemeral",
			"--skip-git-repo-check",
			"--ignore-rules",
			"-C", workDir,
			"-s", "read-only",
		}
		if schemaPath != "" {
			args = append(args, "--output-schema", schemaPath)
		}
		if outFile != "" {
			args = append(args, "-o", outFile)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		// "-" instructs codex exec to read the prompt from stdin.
		args = append(args, "-")
		return "codex", args, nil
	case "claude":
		args := []string{
			"-p",
			"--output-format", "stream-json",
			"--verbose",
			"--tools", "",
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		return "claude", args, nil
	case "agy":
		args := []string{
			"--input-format", "stream-json",
			"--output-format", "stream-json",
			"--disable-slash-commands",
			"--sandbox",
			"--print=",
		}
		if schemaPath != "" {
			args = append(args, "--json-schema", schemaPath)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		return "agy", args, nil
	default:
		return "", nil, fmt.Errorf("unsupported local judge runner %q", runner)
	}
}

func callLocalAgentJudge(ctx context.Context, cfg Config, prompt string) (string, error) {
	// Isolated empty working directory with no repo files, skills, or kbctl binary.
	emptyDir, err := os.MkdirTemp("", "kb-judge-*")
	if err != nil {
		return "", fmt.Errorf("create isolated judge dir: %w", err)
	}
	defer os.RemoveAll(emptyDir)

	// Store schema/output metadata in a sibling temp dir so workDir stays completely empty.
	metaDir, err := os.MkdirTemp("", "kb-judge-meta-*")
	if err != nil {
		return "", fmt.Errorf("create judge meta dir: %w", err)
	}
	defer os.RemoveAll(metaDir)

	schemaPath := filepath.Join(metaDir, "judge_schema.json")
	if err := os.WriteFile(schemaPath, []byte(judgeJSONSchema), 0600); err != nil {
		return "", fmt.Errorf("write judge schema: %w", err)
	}
	outFile := filepath.Join(metaDir, "last_message.txt")

	bin, args, err := judgeSubprocessCommand(cfg.JudgeRunner, cfg.JudgeModel, emptyDir, schemaPath, outFile)
	if err != nil {
		return "", err
	}

	stdinPayload := prompt
	if cfg.JudgeRunner == "agy" {
		// agy --input-format stream-json reads one NDJSON user message line from stdin.
		msgBytes, err := json.Marshal(map[string]any{
			"event":   "user",
			"message": map[string]string{"content": prompt},
		})
		if err != nil {
			return "", fmt.Errorf("encode agy judge prompt: %w", err)
		}
		stdinPayload = string(msgBytes) + "\n"
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = emptyDir
	cmd.Env = evalrun.Environment(emptyDir, "")
	cmd.Stdin = strings.NewReader(stdinPayload)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("judge (%s) timed out after %s", cfg.JudgeRunner, cfg.JudgeTimeout)
		}
		errDetail := strings.TrimSpace(stderr.String())
		if errDetail == "" {
			errDetail = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("judge (%s) failed: %v (%s)", cfg.JudgeRunner, runErr, truncateStr(errDetail, 300))
	}

	// Prefer explicit last-message file when produced by codex -o.
	if cfg.JudgeRunner == "codex" {
		if data, err := os.ReadFile(outFile); err == nil {
			if txt := strings.TrimSpace(string(data)); txt != "" {
				return txt, nil
			}
		}
	}

	// Parse structured stream-json / JSONL trace to extract final assistant text.
	tr := ParseTrace(cfg.JudgeRunner, stdout.String(), stderr.String(), "", "")
	if tr.RunnerError != "" && strings.TrimSpace(tr.FinalOutput) == "" {
		return "", fmt.Errorf("judge (%s) stream error: %s", cfg.JudgeRunner, tr.RunnerError)
	}
	if strings.TrimSpace(tr.FinalOutput) != "" {
		return tr.FinalOutput, nil
	}
	// Fallback to raw stdout if runner emitted plain text/JSON directly.
	if raw := strings.TrimSpace(stdout.String()); raw != "" {
		return raw, nil
	}
	return "", fmt.Errorf("judge (%s) produced empty response", cfg.JudgeRunner)
}

func redactSecret(s, key string) string {
	if key != "" {
		s = strings.ReplaceAll(s, key, "[REDACTED]")
	}
	return secretPattern.ReplaceAllString(s, "${1}[REDACTED]")
}
