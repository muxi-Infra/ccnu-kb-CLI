package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/evalrun"
)

// TestCase mirrors one JSONL record in evals/dataset.jsonl.
type TestCase struct {
	ID                 string  `json:"id"`
	Category           string  `json:"category"`
	Input              string  `json:"input"`
	ShouldTrigger      bool    `json:"should_trigger"`
	ExpectedCLIPattern *string `json:"expected_cli_pattern"`
}

// CLICall captures one shell/CLI invocation extracted from an execution trace.
type CLICall struct {
	Command  string `json:"command"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

// Trace is the normalized representation of one headless agent execution.
type Trace struct {
	Runner         string    `json:"runner"`
	RunnerExitCode int       `json:"runner_exit_code"`
	RunnerError    string    `json:"runner_error,omitempty"`
	SkillLoaded    bool      `json:"skill_loaded"`
	SkillEvidence  []string  `json:"skill_evidence,omitempty"`
	CLICalls       []CLICall `json:"cli_calls"`
	FinalOutput    string    `json:"final_output"`
	RawTrace       string    `json:"raw_trace"`
}

// CheckResult holds the outcome and explanation of a single code-based assertion.
type CheckResult struct {
	Passed bool   `json:"passed"`
	Reason string `json:"reason"`
}

// EvalResult mirrors one JSONL record written to evals/results.jsonl.
type EvalResult struct {
	Status             string      `json:"status"`
	ID                 string      `json:"id"`
	Category           string      `json:"category"`
	Input              string      `json:"input"`
	ShouldTrigger      bool        `json:"should_trigger"`
	ExpectedCLIPattern *string     `json:"expected_cli_pattern"`
	Passed             bool        `json:"passed"`
	FailureReasons     []string    `json:"failure_reasons"`
	TriggerCheck       CheckResult `json:"trigger_check"`
	CLICheck           CheckResult `json:"cli_check"`
	SkillLoaded        bool        `json:"skill_loaded"`
	SkillEvidence      []string    `json:"skill_evidence,omitempty"`
	CLICalls           []CLICall   `json:"cli_calls"`
	FinalOutput        string      `json:"final_output"`
	RawTrace           string      `json:"raw_trace"`
	Runner             string      `json:"runner"`
	RunnerExitCode     int         `json:"runner_exit_code"`
	DurationMs         int64       `json:"duration_ms"`
}

// Config holds runtime options for run_eval.go.
type Config struct {
	RunsDir            string
	RunID              string
	Resume             bool
	mockURL            string
	DatasetPath        string
	OutputPath         string
	TracesDir          string
	Runner             string
	RunnerCmd          string
	Model              string
	SkillName          string
	SkillPath          string
	WorkDir            string
	Timeout            time.Duration
	Concurrency        int
	OnlyIDs            string
	MockKBServer       bool
	AgySkipPermissions bool
	CodexSandbox       string
	OpenAIBaseURL      string
	OpenAIAPIKey       string
	MaxTurns           int
	FailUnder          float64
}

func main() {
	if code, ok := evalrun.MockCLI(); ok {
		os.Exit(code)
	}
	cfg := parseFlags()
	if err := run(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "[eval] error: %v\n", err)
		os.Exit(1)
	}
}

func parseFlags() Config {
	var cfg Config
	flag.StringVar(&cfg.DatasetPath, "dataset", filepath.Join("evals", "dataset.jsonl"), "Path to dataset JSONL file")
	flag.StringVar(&cfg.RunsDir, "runs-dir", filepath.Join("evals", "runs"), "Batch archive root")
	flag.StringVar(&cfg.RunID, "run-id", "", "Batch ID (default: timestamp and runner)")
	flag.BoolVar(&cfg.Resume, "resume", false, "Resume --run-id, skipping completed assertions")
	flag.StringVar(&cfg.OutputPath, "output", "", "Optional additional results JSONL export")
	flag.StringVar(&cfg.TracesDir, "traces-dir", "", "Replay source (default: evals/traces), or additional trace export directory")
	flag.StringVar(&cfg.Runner, "runner", "auto", "Execution backend: auto | agy | codex | claude | openai | custom | replay")
	flag.StringVar(&cfg.RunnerCmd, "runner-cmd", "", "Shell command template for --runner custom (use {prompt} placeholder)")
	flag.StringVar(&cfg.Model, "model", "", "Optional model override for the runner")
	flag.StringVar(&cfg.SkillName, "skill-name", "ccnu-kb-cli", "Expected skill name to detect in traces")
	flag.StringVar(&cfg.SkillPath, "skill-path", filepath.Join("skills", "ccnu-kb-cli", "SKILL.md"), "Path to SKILL.md")
	flag.StringVar(&cfg.WorkDir, "workdir", ".", "Workspace root directory for headless execution")
	flag.DurationVar(&cfg.Timeout, "timeout", 120*time.Second, "Timeout per test case")
	flag.IntVar(&cfg.Concurrency, "concurrency", 1, "Number of test cases to execute in parallel")
	flag.StringVar(&cfg.OnlyIDs, "only", "", "Optional comma-separated list of test case IDs to run")
	flag.BoolVar(&cfg.MockKBServer, "mock-kb-server", false, "Start a local mock ccnu-kb-service and set CCNU_KB_BASE_URL for kbctl calls")
	flag.BoolVar(&cfg.AgySkipPermissions, "agy-skip-permissions", false, "Pass --dangerously-skip-permissions when using --runner agy")
	flag.StringVar(&cfg.CodexSandbox, "codex-sandbox", "read-only", "Sandbox mode for --runner codex (read-only|workspace-write|danger-full-access)")
	flag.StringVar(&cfg.OpenAIBaseURL, "openai-base-url", "", "Base URL for --runner openai (defaults to OPENAI_BASE_URL or https://api.openai.com/v1)")
	flag.StringVar(&cfg.OpenAIAPIKey, "openai-api-key", "", "API key for --runner openai (defaults to OPENAI_API_KEY)")
	flag.IntVar(&cfg.MaxTurns, "max-turns", 6, "Max tool-calling turns per test case in --runner openai")
	flag.Float64Var(&cfg.FailUnder, "fail-under", 0, "Exit non-zero if overall pass rate (%) is strictly below this threshold")
	flag.Parse()
	if cfg.OpenAIBaseURL == "" {
		cfg.OpenAIBaseURL = envOrDefault("OPENAI_BASE_URL", "https://api.openai.com/v1")
	}
	if cfg.OpenAIAPIKey == "" {
		cfg.OpenAIAPIKey = os.Getenv("OPENAI_API_KEY")
	}
	return cfg
}

func run(cfg Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runContext(ctx, cfg)
}

func batchManifest(cfg Config, cases []TestCase) (evalrun.Manifest, error) {
	data, err := os.ReadFile(cfg.DatasetPath)
	if err != nil {
		return evalrun.Manifest{}, err
	}
	m := evalrun.Manifest{
		Version: 1, Runner: cfg.Runner, Model: cfg.Model,
		Dataset: evalrun.Digest(data), SkillName: cfg.SkillName, Mock: cfg.MockKBServer,
		Timeout: cfg.Timeout, MaxTurns: cfg.MaxTurns, Sandbox: cfg.CodexSandbox, SkipPermissions: cfg.AgySkipPermissions,
	}
	for _, tc := range cases {
		m.Cases = append(m.Cases, tc.ID)
	}
	if cfg.Runner != "replay" {
		path := cfg.SkillPath
		if !filepath.IsAbs(path) {
			path = filepath.Join(cfg.WorkDir, path)
		}
		if body, err := os.ReadFile(path); err == nil {
			m.Skill = evalrun.Digest(body)
		} else if cfg.Runner == "openai" {
			return m, err
		}
		git := exec.Command("git", "-C", cfg.WorkDir, "rev-parse", "HEAD")
		git.Env = evalrun.Environment(cfg.WorkDir, "")
		if commit, err := git.Output(); err == nil {
			m.Commit = strings.TrimSpace(string(commit))
		}
	}
	settings, _ := json.Marshal([]string{cfg.WorkDir, cfg.SkillPath, cfg.RunnerCmd, cfg.OpenAIBaseURL, cfg.TracesDir, os.Getenv("CCNU_KB_BASE_URL")})
	m.Settings = evalrun.Digest(settings)
	return m, nil
}

func runContext(ctx context.Context, cfg Config) error {
	var err error
	cfg.WorkDir, err = filepath.Abs(cfg.WorkDir)
	if err != nil {
		return err
	}
	cases, err := loadDataset(cfg.DatasetPath)
	if err != nil {
		return fmt.Errorf("load dataset %s: %w", cfg.DatasetPath, err)
	}
	cases, err = filterCases(cases, cfg.OnlyIDs)
	if err != nil {
		return err
	}
	if len(cases) == 0 {
		return errors.New("no test cases selected")
	}
	cfg.Runner, err = resolveRunner(cfg)
	if err != nil {
		return err
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 120 * time.Second
	}
	cfg.Concurrency = min(max(cfg.Concurrency, 1), len(cases))
	if cfg.Runner == "openai" && cfg.Model == "" {
		cfg.Model = envOrDefault("OPENAI_MODEL", "gpt-4o-mini")
	}
	if cfg.Runner == "replay" && cfg.TracesDir == "" {
		cfg.TracesDir = filepath.Join("evals", "traces")
	}
	if cfg.RunsDir == "" {
		cfg.RunsDir = filepath.Join(filepath.Dir(cfg.DatasetPath), "runs")
	}
	manifest, err := batchManifest(cfg, cases)
	if err != nil {
		return err
	}
	dir, err := evalrun.OpenBatch(cfg.RunsDir, cfg.RunID, cfg.Resume, manifest)
	if err != nil {
		return err
	}
	lock, err := evalrun.LockBatch(dir)
	if err != nil {
		return fmt.Errorf("cannot lock batch %s (another process may be running): %w", dir, err)
	}
	defer lock.Close()
	fmt.Printf("[eval] run-id=%s runner=%s cases=%d concurrency=%d dir=%s\n", filepath.Base(dir), cfg.Runner, len(cases), cfg.Concurrency, dir)
	path := filepath.Join(dir, "results.jsonl")
	results := make([]EvalResult, len(cases))
	indices := make(map[string]int, len(cases))
	for i, tc := range cases {
		indices[tc.ID] = i
	}
	if cfg.Resume {
		seen := map[string]bool{}
		err = evalrun.ReadJournal(path, func(r EvalResult) error {
			i, ok := indices[r.ID]
			if !ok || seen[r.ID] || r.Input != cases[i].Input {
				return fmt.Errorf("unexpected or duplicate case %q", r.ID)
			}
			seen[r.ID] = true
			switch r.Status {
			case "passed", "failed":
				if r.Passed != (r.Status == "passed") {
					return fmt.Errorf("inconsistent status for %s", r.ID)
				}
				if _, err := os.Stat(filepath.Join(dir, "traces", r.ID+".json")); err != nil {
					return fmt.Errorf("missing archived trace: %w", err)
				}
				results[i] = r
			case "error", "timeout": // Retry infrastructure failures.
			default:
				return fmt.Errorf("invalid status for %s", r.ID)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if err := writeResults(path, results); err != nil {
		return err
	}
	pending := make(chan int, len(cases))
	for i, r := range results {
		if r.ID == "" {
			pending <- i
		}
	}
	close(pending)
	fmt.Printf("[eval] completed=%d pending=%d\n", len(cases)-len(pending), len(pending))
	if len(pending) > 0 {
		if cfg.Resume {
			if err := os.Remove(filepath.Join(dir, "summary.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if cfg.MockKBServer && cfg.Runner != "replay" {
			srv := startMockKBServer()
			defer srv.Close()
			cfg.mockURL = srv.URL
		}
		if err := runPending(ctx, cfg, dir, path, cases, pending, results); err != nil {
			return err
		}
	}
	if err := writeResults(path, results); err != nil {
		return err
	}
	if cfg.OutputPath != "" && cfg.OutputPath != path {
		if err := writeResults(cfg.OutputPath, results); err != nil {
			return err
		}
	}
	counts := map[string]int{"passed": 0, "failed": 0, "error": 0, "timeout": 0}
	for _, r := range results {
		counts[r.Status]++
	}
	passRate := printSummary(results, path, counts)
	if err := evalrun.WriteJSON(filepath.Join(dir, "summary.json"), map[string]any{"total": len(results), "counts": counts, "pass_rate": passRate}); err != nil {
		return err
	}
	if counts["error"]+counts["timeout"] > 0 {
		return fmt.Errorf("%d execution errors, %d timeouts", counts["error"], counts["timeout"])
	}
	if passRate < cfg.FailUnder {
		return fmt.Errorf("pass rate %.1f%% is below --fail-under %.1f%%", passRate, cfg.FailUnder)
	}
	return nil
}

// Workers execute independently. Only the collector commits trace/result pairs.
func runPending(parent context.Context, cfg Config, dir, path string, cases []TestCase, pending <-chan int, results []EvalResult) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	type completed struct {
		idx     int
		trace   Trace
		elapsed int64
	}
	done := make(chan completed)
	var wg sync.WaitGroup
	for range cfg.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range pending {
				if ctx.Err() != nil {
					return
				}
				start := time.Now()
				trace := executeCase(ctx, cfg, cases[i])
				if ctx.Err() != nil {
					return
				}
				select {
				case done <- completed{i, trace, time.Since(start).Milliseconds()}:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	go func() { wg.Wait(); close(done) }()
	for item := range done {
		if err != nil {
			continue
		}
		tc := cases[item.idx]
		tr := item.trace
		if err = saveTraceFile(filepath.Join(dir, "traces"), tc.ID, tr); err == nil && cfg.Runner != "replay" && cfg.TracesDir != "" {
			err = saveTraceFile(cfg.TracesDir, tc.ID, tr)
		}
		r := EvaluateCase(tc, tr, cfg.SkillName)
		r.DurationMs = item.elapsed
		if err == nil {
			err = enc.Encode(r)
		}
		if err == nil {
			err = f.Sync()
		}
		if err != nil {
			cancel()
			err = fmt.Errorf("commit case %s: %w", tc.ID, err)
			continue
		}
		results[item.idx] = r
		printCaseLine(r)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return parent.Err()
}

func loadDataset(path string) ([]TestCase, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var cases []TestCase
	seen := map[string]bool{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var tc TestCase
		if err := json.Unmarshal([]byte(line), &tc); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		id := strings.ToLower(tc.ID)
		if !evalrun.ValidID(tc.ID) || seen[id] {
			return nil, fmt.Errorf("line %d: invalid or duplicate id %q", lineNo, tc.ID)
		}
		seen[id] = true
		if tc.ExpectedCLIPattern != nil {
			if _, err := regexp.Compile(*tc.ExpectedCLIPattern); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
		}
		cases = append(cases, tc)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return cases, nil
}

func filterCases(cases []TestCase, onlyCSV string) ([]TestCase, error) {
	onlyCSV = strings.TrimSpace(onlyCSV)
	if onlyCSV == "" {
		return cases, nil
	}
	wanted := make(map[string]bool)
	for _, id := range strings.Split(onlyCSV, ",") {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			wanted[trimmed] = true
		}
	}
	var out []TestCase
	for _, tc := range cases {
		if wanted[tc.ID] {
			out = append(out, tc)
			delete(wanted, tc.ID)
		}
	}
	if len(wanted) > 0 {
		return nil, fmt.Errorf("unknown case IDs in --only: %v", wanted)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no test cases matched --only=%q", onlyCSV)
	}
	return out, nil
}

func writeResults(path string, results []EvalResult) error {
	return evalrun.Atomic(path, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		for _, r := range results {
			if r.ID == "" {
				continue
			}
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return nil
	})
}

func saveTraceFile(dir, id string, trace Trace) error {
	return evalrun.WriteJSON(filepath.Join(dir, id+".json"), trace)
}

func resolveRunner(cfg Config) (string, error) {
	r := strings.ToLower(strings.TrimSpace(cfg.Runner))
	switch r {
	case "agy", "codex", "claude", "openai", "custom", "replay":
		if r == "custom" && strings.TrimSpace(cfg.RunnerCmd) == "" {
			return "", errors.New("--runner custom requires --runner-cmd")
		}
		if r == "openai" && strings.TrimSpace(cfg.OpenAIAPIKey) == "" {
			return "", errors.New("--runner openai requires OPENAI_API_KEY or --openai-api-key")
		}
		return r, nil
	case "", "auto":
		if strings.TrimSpace(cfg.OpenAIAPIKey) != "" {
			return "openai", nil
		}
		for _, candidate := range []string{"agy", "codex", "claude"} {
			if _, err := exec.LookPath(candidate); err == nil {
				return candidate, nil
			}
		}
		return "", errors.New("auto runner detection failed: set OPENAI_API_KEY, install agy/codex/claude on PATH, or pass --runner custom / --runner replay")
	default:
		return "", fmt.Errorf("unsupported --runner %q (expected auto|agy|codex|claude|openai|custom|replay)", cfg.Runner)
	}
}

func executionError(runner string, err error) Trace {
	return Trace{Runner: runner, RunnerExitCode: -1, RunnerError: err.Error()}
}

var secretPattern = regexp.MustCompile(`(?i)(bearer\s+|(?:api[_-]?key|password|access[_-]?token|authorization)["']?\s*[:=]\s*["']?(?:bearer\s+)?)([^\s"',}]+)`)

func redactTrace(t *Trace, key string) {
	clean := func(s string) string {
		if key != "" {
			s = strings.ReplaceAll(s, key, "[REDACTED]")
		}
		return secretPattern.ReplaceAllString(s, "${1}[REDACTED]")
	}
	t.RawTrace = clean(t.RawTrace)
	t.RunnerError = clean(t.RunnerError)
	t.FinalOutput = clean(t.FinalOutput)
	for i, s := range t.SkillEvidence {
		t.SkillEvidence[i] = clean(s)
	}
	for i := range t.CLICalls {
		c := &t.CLICalls[i]
		c.Command = clean(c.Command)
		c.Stdout = clean(c.Stdout)
		c.Stderr = clean(c.Stderr)
	}
}

func executeCase(parent context.Context, cfg Config, tc TestCase) (tr Trace) {
	ctx, cancel := context.WithTimeout(parent, cfg.Timeout)
	defer cancel()
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			tr.RunnerExitCode = -1
			tr.RunnerError = "timeout after " + cfg.Timeout.String()
		}
		redactTrace(&tr, cfg.OpenAIAPIKey)
	}()
	if cfg.Runner == "replay" {
		return runReplay(cfg, tc)
	}
	if cfg.Runner == "openai" {
		return runOpenAI(ctx, cfg, tc)
	}
	dir, err := os.MkdirTemp("", "kb-eval-*")
	if err != nil {
		return executionError(cfg.Runner, err)
	}
	defer os.RemoveAll(dir)
	if err := evalrun.Populate(cfg.WorkDir, dir, cfg.SkillPath, cfg.mockURL); err != nil {
		return executionError(cfg.Runner, err)
	}
	cfg.WorkDir = dir
	extraEnv := evalrun.Environment(dir, cfg.mockURL)
	switch cfg.Runner {
	case "agy":
		return runAgy(ctx, cfg, tc, extraEnv)
	case "codex":
		return runCodex(ctx, cfg, tc, extraEnv)
	case "claude":
		return runClaude(ctx, cfg, tc, extraEnv)
	case "custom":
		return runCustom(ctx, cfg, tc, extraEnv)
	default:
		return executionError(cfg.Runner, fmt.Errorf("unsupported runner %s", cfg.Runner))
	}
}

func runAgy(ctx context.Context, cfg Config, tc TestCase, extraEnv []string) Trace {
	args := []string{"-p", tc.Input, "--output-format", "stream-json", "--mode", "auto"}
	if cfg.AgySkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	return runSubprocessTrace(ctx, "agy", "agy", args, cfg.WorkDir, extraEnv, cfg.SkillName, cfg.SkillPath)
}

func runCodex(ctx context.Context, cfg Config, tc TestCase, extraEnv []string) Trace {
	args := []string{"exec", "--json", "--ephemeral", "--skip-git-repo-check", "-C", cfg.WorkDir}
	if cfg.CodexSandbox != "" {
		args = append(args, "-s", cfg.CodexSandbox)
	}
	if cfg.Model != "" {
		args = append(args, "-m", cfg.Model)
	}
	args = append(args, tc.Input)
	return runSubprocessTrace(ctx, "codex", "codex", args, cfg.WorkDir, extraEnv, cfg.SkillName, cfg.SkillPath)
}

func runClaude(ctx context.Context, cfg Config, tc TestCase, extraEnv []string) Trace {
	args := []string{"-p", tc.Input, "--output-format", "stream-json", "--verbose"}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	return runSubprocessTrace(ctx, "claude", "claude", args, cfg.WorkDir, extraEnv, cfg.SkillName, cfg.SkillPath)
}

func runCustom(ctx context.Context, cfg Config, tc TestCase, extraEnv []string) Trace {
	rendered := strings.ReplaceAll(cfg.RunnerCmd, "{prompt}", shellQuote(tc.Input))
	var name string
	var args []string
	if runtime.GOOS == "windows" {
		name = "pwsh"
		if _, err := exec.LookPath("pwsh"); err != nil {
			name = "powershell"
		}
		args = []string{"-NoProfile", "-Command", rendered}
	} else {
		name = "sh"
		args = []string{"-c", rendered}
	}
	return runSubprocessTrace(ctx, "custom", name, args, cfg.WorkDir, extraEnv, cfg.SkillName, cfg.SkillPath)
}

func runSubprocessTrace(ctx context.Context, runnerName, bin string, args []string, workDir string, env []string, skillName, skillPath string) Trace {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = workDir
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	runnerErr := ""
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			exitCode = -1
			runnerErr = fmt.Sprintf("timeout after running %s", runnerName)
		} else {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
				runnerErr = err.Error()
			} else {
				exitCode = -1
				runnerErr = err.Error()
			}
		}
	}

	trace := ParseTrace(runnerName, stdout.String(), stderr.String(), skillName, skillPath)
	trace.RunnerExitCode = exitCode
	if runnerErr != "" {
		trace.RunnerError = runnerErr
	}
	return trace
}

func runReplay(cfg Config, tc TestCase) Trace {
	for _, ext := range []string{".json", ".jsonl", ".log", ".txt"} {
		path := filepath.Join(cfg.TracesDir, tc.ID+ext)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return executionError("replay", err)
		}
		if ext == ".json" {
			var saved Trace
			if err := json.Unmarshal(data, &saved); err != nil {
				return executionError("replay", fmt.Errorf("invalid trace %s: %w", path, err))
			}
			if saved.Runner != "" || saved.RawTrace != "" || len(saved.CLICalls) > 0 {
				return saved
			}
			var event map[string]any
			if json.Unmarshal(data, &event) != nil || getString(event, "type") == "" {
				return executionError("replay", fmt.Errorf("unrecognized trace %s", path))
			}
			data, _ = json.Marshal(event)
		}
		if ext == ".jsonl" {
			for _, line := range bytes.Split(data, []byte("\n")) {
				line = bytes.TrimSpace(line)
				if len(line) > 0 && (line[0] != '{' || !json.Valid(line)) {
					return executionError("replay", fmt.Errorf("invalid JSONL trace %s", path))
				}
			}
		}
		return ParseTrace("replay", string(data), "", cfg.SkillName, cfg.SkillPath)
	}
	return executionError("replay", fmt.Errorf("trace file not found for %s in %s", tc.ID, cfg.TracesDir))
}

// --- OpenAI-compatible API headless runner ---

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatCompletionReq struct {
	Model       string        `json:"model"`
	Temperature float64       `json:"temperature"`
	Messages    []chatMessage `json:"messages"`
	Tools       []any         `json:"tools"`
}

type chatCompletionResp struct {
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

func runOpenAI(ctx context.Context, cfg Config, tc TestCase) Trace {
	trace := Trace{
		Runner:   "openai",
		CLICalls: []CLICall{},
	}

	skillFullPath := cfg.SkillPath
	if !filepath.IsAbs(skillFullPath) {
		skillFullPath = filepath.Join(cfg.WorkDir, skillFullPath)
	}
	skillBytes, err := os.ReadFile(skillFullPath)
	if err != nil {
		trace.RunnerExitCode = -1
		trace.RunnerError = fmt.Sprintf("read skill file %s: %v", skillFullPath, err)
		return trace
	}
	skillBody := string(skillBytes)
	skillDesc := extractSkillDescription(skillBody)

	model := cfg.Model
	if model == "" {
		model = envOrDefault("OPENAI_MODEL", "gpt-4o-mini")
	}
	maxTurns := cfg.MaxTurns
	if maxTurns < 1 {
		maxTurns = 6
	}

	systemPrompt := fmt.Sprintf(`You are an AI assistant working in the repository %s.
You have access to two tools:
1. load_skill: Load a skill's instructions when the user's request falls within that skill's scope.
2. run_command: Run one kbctl command directly. Pass stdin separately. Shell scripts and pipelines are disabled.

Available skills:
- %s: %s

Rules:
- Only call load_skill("%s") when the user's request actually matches this skill's scope.
- Do NOT load the skill for unrelated tasks (other universities, personal/real-time info like grades/weather/canteen, write/delete/ingestion tasks, or normal Go repo development).
- When the skill is loaded, follow its instructions strictly. If required parameters are missing or ambiguous in a way that would produce an invalid command, ask the user for clarification instead of running an invalid command.`,
		cfg.WorkDir, cfg.SkillName, skillDesc, cfg.SkillName)

	tools := []any{
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "load_skill",
				"description": "Load the full instructions for an available skill by name.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{
							"type":        "string",
							"description": "The exact skill name to load.",
						},
					},
					"required": []string{"name"},
				},
			},
		},
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "run_command",
				"description": "Run one kbctl command, without a shell, and return exit_code, stdout, and stderr.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{
							"type":        "string",
							"description": "One kbctl command with quoted arguments.",
						},
						"stdin": map[string]any{"type": "string", "description": "Optional input for --stdin"},
					},
					"required": []string{"command"},
				},
			},
		},
	}

	messages := []chatMessage{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: tc.Input},
	}

	var rawEvents []any
	httpClient := &http.Client{Timeout: cfg.Timeout}
	endpoint := strings.TrimRight(cfg.OpenAIBaseURL, "/") + "/chat/completions"

	finished := false
	for turn := 0; turn < maxTurns; turn++ {
		reqBody, err := json.Marshal(chatCompletionReq{
			Model:       model,
			Temperature: 0,
			Messages:    messages,
			Tools:       tools,
		})
		if err != nil {
			trace.RunnerExitCode = -1
			trace.RunnerError = err.Error()
			break
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
		if err != nil {
			trace.RunnerExitCode = -1
			trace.RunnerError = err.Error()
			break
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+cfg.OpenAIAPIKey)

		resp, err := httpClient.Do(req)
		if err != nil {
			trace.RunnerExitCode = -1
			trace.RunnerError = fmt.Sprintf("openai request failed: %v", err)
			break
		}
		respBytes, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			trace.RunnerExitCode = -1
			trace.RunnerError = fmt.Sprintf("read openai response: %v", readErr)
			break
		}

		var response any = json.RawMessage(respBytes)
		if !json.Valid(respBytes) {
			response = string(respBytes)
		}
		rawEvents = append(rawEvents, map[string]any{
			"turn":        turn + 1,
			"http_status": resp.StatusCode,
			"response":    response,
		})

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			trace.RunnerExitCode = -1
			trace.RunnerError = fmt.Sprintf("openai HTTP %d: %s", resp.StatusCode, truncateStr(string(respBytes), 400))
			break
		}

		var parsed chatCompletionResp
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			trace.RunnerExitCode = -1
			trace.RunnerError = fmt.Sprintf("decode openai response: %v", err)
			break
		}
		if parsed.Error != nil {
			trace.RunnerExitCode = -1
			trace.RunnerError = parsed.Error.Message
			break
		}
		if len(parsed.Choices) == 0 {
			trace.RunnerExitCode = -1
			trace.RunnerError = "openai returned empty choices"
			break
		}

		msg := parsed.Choices[0].Message
		messages = append(messages, msg)

		if len(msg.ToolCalls) == 0 {
			trace.FinalOutput = anyToString(msg.Content)
			finished = strings.TrimSpace(trace.FinalOutput) != "" && parsed.Choices[0].FinishReason != "length"
			break
		}

		for _, call := range msg.ToolCalls {
			switch call.Function.Name {
			case "load_skill":
				var args struct {
					Name string `json:"name"`
				}
				if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || strings.TrimSpace(args.Name) == "" {
					return executionError("openai", errors.New("invalid load_skill arguments"))
				}
				var toolOut string
				if strings.EqualFold(strings.TrimSpace(args.Name), cfg.SkillName) {
					trace.SkillLoaded = true
					trace.SkillEvidence = appendUnique(trace.SkillEvidence, "load_skill:"+args.Name)
					toolOut = skillBody
				} else {
					toolOut = fmt.Sprintf("skill %q not found", args.Name)
				}
				rawEvents = append(rawEvents, map[string]any{
					"tool": "load_skill",
					"args": args,
				})
				messages = append(messages, chatMessage{
					Role:       "tool",
					ToolCallID: call.ID,
					Content:    toolOut,
				})

			case "run_command":
				var args struct {
					Command string `json:"command"`
					Stdin   string `json:"stdin"`
				}
				if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || strings.TrimSpace(args.Command) == "" {
					return executionError("openai", errors.New("invalid run_command arguments"))
				}
				cliCall := execLocalCommand(ctx, args.Command, args.Stdin, cfg.mockURL)
				trace.CLICalls = append(trace.CLICalls, cliCall)
				resultJSON, _ := json.Marshal(cliCall)
				rawEvents = append(rawEvents, map[string]any{
					"tool":   "run_command",
					"result": cliCall,
				})
				messages = append(messages, chatMessage{
					Role:       "tool",
					ToolCallID: call.ID,
					Content:    string(resultJSON),
				})

			default:
				messages = append(messages, chatMessage{
					Role:       "tool",
					ToolCallID: call.ID,
					Content:    fmt.Sprintf("unknown tool %q", call.Function.Name),
				})
			}
		}
	}

	if !finished && trace.RunnerError == "" {
		trace.RunnerError = "incomplete OpenAI response or max turns reached"
		trace.RunnerExitCode = -1
	}
	rawBytes, _ := json.Marshal(rawEvents)
	trace.RawTrace = string(rawBytes)
	return trace
}

func execLocalCommand(ctx context.Context, command, stdin, mock string) CLICall {
	var stdout, stderr bytes.Buffer
	args, err := evalrun.Args(command)
	code := 1
	if err != nil {
		stderr.WriteString(err.Error())
	} else {
		code = evalrun.RunKB(ctx, args, strings.NewReader(stdin), &stdout, &stderr, mock)
	}
	return CLICall{Command: command, ExitCode: &code, Stdout: stdout.String(), Stderr: stderr.String()}
}

// --- Trace parsing across headless runners (agy / codex / claude / custom) ---

// ParseTrace extracts normalized skill-loading evidence, CLI calls with exit codes,
// and final output from raw stdout/stderr logs (supporting JSONL streams and plain logs).
func ParseTrace(runner, stdout, stderr, skillName, skillPath string) Trace {
	raw := stdout
	if stderr != "" {
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			raw += "\n"
		}
		raw += stderr
	}

	trace := Trace{
		Runner:   runner,
		CLICalls: []CLICall{},
		RawTrace: raw,
	}

	// Track tool calls by ID so subsequent tool_result events attach exit codes.
	callIndexByID := make(map[string]toolRef)
	var finalTexts []string
	parsedAnyJSON := false

	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var evt map[string]any
		if err := json.Unmarshal([]byte(trimmed), &evt); err != nil {
			trace.RunnerError = "invalid JSON event"
			continue
		}
		parsedAnyJSON = true
		processJSONEvent(evt, &trace, callIndexByID, &finalTexts, skillName, skillPath)
	}

	for _, ref := range callIndexByID {
		if ref.evidence != "" {
			trace.SkillLoaded = true
			trace.SkillEvidence = appendUnique(trace.SkillEvidence, ref.evidence)
		}
	}
	for _, call := range trace.CLICalls {
		if call.ExitCode != nil && *call.ExitCode == 0 && commandReadsSkill(call.Command, skillName, skillPath) {
			trace.SkillLoaded = true
			trace.SkillEvidence = appendUnique(trace.SkillEvidence, "command_read_skill:"+call.Command)
		}
	}
	if !parsedAnyJSON && (runner == "codex" || runner == "agy" || runner == "claude") {
		trace.RunnerError = "missing structured runner output"
	} else if !parsedAnyJSON && strings.TrimSpace(stdout) != "" {
		// Fallback for unstructured custom text logs.
		parsePlainTextFallback(stdout, &trace, skillName, skillPath)
	}

	if trace.FinalOutput == "" && len(finalTexts) > 0 {
		trace.FinalOutput = strings.TrimSpace(finalTexts[len(finalTexts)-1])
	}
	if trace.FinalOutput == "" && !parsedAnyJSON {
		trace.FinalOutput = strings.TrimSpace(stdout)
	}
	return trace
}

type toolRef struct {
	index    int
	evidence string
}

func processJSONEvent(evt map[string]any, trace *Trace, callIndexByID map[string]toolRef, finalTexts *[]string, skillName, skillPath string) {
	evtType := strings.ToLower(getString(evt, "type"))

	// 1. Direct skill activation events (some CLIs emit explicit skill events).
	if evtType == "turn.failed" || evtType == "error" || (evtType == "result" && evt["is_error"] == true) {
		trace.RunnerError = "runner reported " + evtType
	}
	if (evtType == "skill_loaded" || evtType == "skill_activated" || evtType == "skill.loaded" || evtType == "skill") && evt["is_error"] != true {
		if matchesSkillRef(evt, skillName, skillPath) {
			trace.SkillLoaded = true
			trace.SkillEvidence = appendUnique(trace.SkillEvidence, "event:"+evtType)
		}
	}

	// 2. Codex JSONL events: {"type":"item.completed","item":{...}}
	if item, ok := evt["item"].(map[string]any); ok {
		itemType := strings.ToLower(getString(item, "type"))
		switch itemType {
		case "command_execution":
			if evtType == "" || evtType == "item.completed" {
				cmdStr := getString(item, "command")
				if cmdStr != "" {
					call := CLICall{
						Command: cmdStr,
						Stdout:  getString(item, "aggregated_output"),
					}
					if code, ok := getInt(item, "exit_code"); ok {
						call.ExitCode = &code
					}
					trace.CLICalls = append(trace.CLICalls, call)
				}
			}
		case "agent_message":
			if txt := getString(item, "text"); txt != "" {
				*finalTexts = append(*finalTexts, txt)
			}
		case "file_read", "tool_call", "function_call":
			inspectToolUse(item, trace, callIndexByID, skillName, skillPath)
		}
	}

	// 3. Claude / Agy stream-json: top-level result text.
	if evtType == "result" {
		if res := getString(evt, "result"); res != "" {
			*finalTexts = append(*finalTexts, res)
		}
		if txt := getString(evt, "text"); txt != "" {
			*finalTexts = append(*finalTexts, txt)
		}
	}

	// 4. Direct tool_use / tool_call / function_call events.
	if evtType == "tool_use" || evtType == "tool_call" || evtType == "function_call" {
		inspectToolUse(evt, trace, callIndexByID, skillName, skillPath)
	}
	if evtType == "tool_result" || evtType == "tool_response" || evtType == "function_response" {
		inspectToolResult(evt, trace, callIndexByID)
	}

	// 5. Message envelopes: {"message":{"role":"assistant","content":[...]}}
	if msg, ok := evt["message"].(map[string]any); ok {
		inspectMessageObject(msg, trace, callIndexByID, finalTexts, skillName, skillPath)
	}
	// Also handle top-level content arrays (e.g. {"role":"assistant","content":[...]}).
	if _, hasContent := evt["content"]; hasContent {
		inspectMessageObject(evt, trace, callIndexByID, finalTexts, skillName, skillPath)
	}
}

func inspectMessageObject(msg map[string]any, trace *Trace, callIndexByID map[string]toolRef, finalTexts *[]string, skillName, skillPath string) {
	role := strings.ToLower(getString(msg, "role"))
	switch content := msg["content"].(type) {
	case string:
		if (role == "assistant" || role == "model") && strings.TrimSpace(content) != "" {
			*finalTexts = append(*finalTexts, content)
		}
	case []any:
		var textParts []string
		for _, rawBlock := range content {
			block, ok := rawBlock.(map[string]any)
			if !ok {
				continue
			}
			bType := strings.ToLower(getString(block, "type"))
			switch bType {
			case "text":
				if t := getString(block, "text"); t != "" {
					textParts = append(textParts, t)
				}
			case "tool_use", "tool_call", "function_call":
				inspectToolUse(block, trace, callIndexByID, skillName, skillPath)
			case "tool_result", "tool_response", "function_response":
				inspectToolResult(block, trace, callIndexByID)
			}
		}
		if (role == "assistant" || role == "model" || role == "") && len(textParts) > 0 {
			*finalTexts = append(*finalTexts, strings.Join(textParts, "\n"))
		}
	}
}

func inspectToolUse(obj map[string]any, trace *Trace, callIndexByID map[string]toolRef, skillName, skillPath string) {
	name := strings.ToLower(firstNonEmpty(
		getString(obj, "name"),
		getString(obj, "tool"),
		getString(obj, "tool_name"),
	))
	callID := firstNonEmpty(
		getString(obj, "id"),
		getString(obj, "call_id"),
		getString(obj, "tool_use_id"),
	)

	inputMap := extractInputMap(obj)
	recordSkill := func(evidence string) {
		if obj["is_error"] == true {
			return
		}
		if code, ok := getInt(obj, "exit_code"); ok && code != 0 {
			return
		}
		if callID != "" {
			callIndexByID[callID] = toolRef{index: -1, evidence: evidence}
			return
		}
		trace.SkillLoaded = true
		trace.SkillEvidence = appendUnique(trace.SkillEvidence, evidence)
	}

	// Skill loader tools (Claude `Skill`, custom `load_skill`, `use_skill`, etc.)
	if isSkillToolName(name) {
		if matchesSkillRef(inputMap, skillName, skillPath) || matchesSkillRef(obj, skillName, skillPath) {
			recordSkill("tool:" + name)
		}
		return
	}

	// File reading tools (`read_file`, `Read`, `view_file`, `open_file`)
	if isFileReadToolName(name) {
		path := firstNonEmpty(
			getString(inputMap, "Path"),
			getString(inputMap, "path"),
			getString(inputMap, "file_path"),
			getString(inputMap, "filepath"),
			getString(inputMap, "target_file"),
		)
		if pathMatchesSkill(path, skillName, skillPath) {
			recordSkill("read_file:" + path)
		}
		return
	}

	// Shell/command execution tools (`run_command`, `Bash`, `shell`, `exec_command`, `terminal`)
	if isShellToolName(name) {
		cmdStr := firstNonEmpty(
			getString(inputMap, "CommandLine"),
			getString(inputMap, "command"),
			getString(inputMap, "cmd"),
			getString(inputMap, "script"),
		)
		if cmdStr != "" {
			call := CLICall{Command: cmdStr}
			if code, ok := getInt(obj, "exit_code"); ok {
				call.ExitCode = &code
			}
			trace.CLICalls = append(trace.CLICalls, call)
			if callID != "" {
				callIndexByID[callID] = toolRef{index: len(trace.CLICalls) - 1}
			}
		}
	}
}

func inspectToolResult(obj map[string]any, trace *Trace, callIndexByID map[string]toolRef) {
	callID := firstNonEmpty(
		getString(obj, "tool_use_id"),
		getString(obj, "call_id"),
		getString(obj, "id"),
	)
	ref, ok := callIndexByID[callID]
	if !ok {
		return
	}
	content := extractToolResultContent(obj)
	code, known := getInt(obj, "exit_code")
	if res, ok := obj["result"].(map[string]any); ok && !known {
		code, known = getInt(res, "exit_code")
	}
	if !known {
		code, known = parseExitCodeFromText(content)
	}
	if isErr, ok := obj["is_error"].(bool); ok {
		if isErr && code == 0 {
			code = 1
		}
		known = true
	}
	if ref.evidence != "" {
		if known && code != 0 {
			delete(callIndexByID, callID)
		}
		return
	}
	target := &trace.CLICalls[ref.index]
	if target.Stdout == "" {
		target.Stdout = content
	}
	if known {
		target.ExitCode = &code
	}
}

func parsePlainTextFallback(text string, trace *Trace, skillName, skillPath string) {
	// Only explicit command records count. A prose mention is not an execution.
	cmdLineRx := regexp.MustCompile(`(?m)^(?:\$\s*|COMMAND:\s*)([^\r\n]+)`)
	for _, match := range cmdLineRx.FindAllStringSubmatch(text, -1) {
		cmdStr := strings.TrimSpace(match[1])
		call := CLICall{Command: cmdStr}
		if code, ok := parseExitCodeFromText(cmdStr); ok {
			call.ExitCode = &code
			if code == 0 && commandReadsSkill(cmdStr, skillName, skillPath) {
				trace.SkillLoaded = true
				trace.SkillEvidence = appendUnique(trace.SkillEvidence, "text:"+cmdStr)
			}
		}
		trace.CLICalls = append(trace.CLICalls, call)
	}
}

// --- Code-Based Evaluator (write-code-eval) ---

// EvaluateCase applies deterministic hard assertions to one (TestCase, Trace) pair:
//  1. Runner execution integrity
//  2. Skill trigger check (trace.SkillLoaded == tc.ShouldTrigger)
//  3. CLI command pattern & exit code 0 check
func EvaluateCase(tc TestCase, trace Trace, skillName string) EvalResult {
	res := EvalResult{
		ID:                 tc.ID,
		Category:           tc.Category,
		Input:              tc.Input,
		ShouldTrigger:      tc.ShouldTrigger,
		ExpectedCLIPattern: tc.ExpectedCLIPattern,
		FailureReasons:     []string{},
		SkillLoaded:        trace.SkillLoaded,
		SkillEvidence:      trace.SkillEvidence,
		CLICalls:           trace.CLICalls,
		FinalOutput:        trace.FinalOutput,
		RawTrace:           trace.RawTrace,
		Runner:             trace.Runner,
		RunnerExitCode:     trace.RunnerExitCode,
	}
	if res.CLICalls == nil {
		res.CLICalls = []CLICall{}
	}

	// Rule 0: Runner infrastructure failure check.
	if trace.RunnerExitCode != 0 && trace.RunnerError == "" {
		trace.RunnerError = fmt.Sprintf("runner exited with code %d", trace.RunnerExitCode)
	}
	if trace.RunnerError == "" && !trace.SkillLoaded && len(trace.CLICalls) == 0 && strings.TrimSpace(trace.FinalOutput) == "" {
		trace.RunnerError = "empty or unrecognized trace"
	}
	if trace.RunnerError != "" {
		res.Status = "error"
		if strings.Contains(strings.ToLower(trace.RunnerError), "timeout") || strings.Contains(trace.RunnerError, "deadline exceeded") {
			res.Status = "timeout"
		}
		reason := fmt.Sprintf("runner_error: %s", trace.RunnerError)
		res.TriggerCheck = CheckResult{Passed: false, Reason: reason}
		res.CLICheck = CheckResult{Passed: false, Reason: reason}
		res.FailureReasons = append(res.FailureReasons, reason)
		res.Passed = false
		return res
	}

	// Rule 1: Skill Trigger Assertion.
	res.TriggerCheck = evaluateTrigger(tc, trace, skillName)
	if !res.TriggerCheck.Passed {
		res.FailureReasons = append(res.FailureReasons, res.TriggerCheck.Reason)
	}

	// Rule 2: CLI Command & Exit Code Assertion.
	res.CLICheck = evaluateCLI(tc, trace)
	if !res.CLICheck.Passed {
		res.FailureReasons = append(res.FailureReasons, res.CLICheck.Reason)
	}

	res.Passed = res.TriggerCheck.Passed && res.CLICheck.Passed
	res.Status = "failed"
	if res.Passed {
		res.Status = "passed"
	}
	return res
}

func evaluateTrigger(tc TestCase, trace Trace, skillName string) CheckResult {
	if tc.ShouldTrigger && !trace.SkillLoaded {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("trigger_miss: expected skill %q to be loaded, but no skill load event was found in trace", skillName),
		}
	}
	if !tc.ShouldTrigger && trace.SkillLoaded {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("false_trigger: expected skill %q NOT to be loaded, but trace loaded it (%s)", skillName, strings.Join(trace.SkillEvidence, ", ")),
		}
	}
	if tc.ShouldTrigger {
		return CheckResult{Passed: true, Reason: "skill loaded as expected"}
	}
	return CheckResult{Passed: true, Reason: "skill not loaded as expected"}
}

func evaluateCLI(tc TestCase, trace Trace) CheckResult {
	// Negative cases: must NOT invoke kbctl (other repo commands like `go test` are permitted).
	if !tc.ShouldTrigger {
		var kbctlCmds []string
		for _, c := range trace.CLICalls {
			if isKbctlCommand(c.Command) {
				kbctlCmds = append(kbctlCmds, c.Command)
			}
		}
		if len(kbctlCmds) > 0 {
			return CheckResult{
				Passed: false,
				Reason: fmt.Sprintf("unexpected_kbctl_on_negative: should_trigger is false, but kbctl was executed: %v", kbctlCmds),
			}
		}
		return CheckResult{Passed: true, Reason: "no kbctl command executed on negative case"}
	}

	// Clarify-first cases (should_trigger=true, expected_cli_pattern=null):
	// agent should clarify with the user rather than executing an invalid kbctl command.
	if tc.ExpectedCLIPattern == nil || strings.TrimSpace(*tc.ExpectedCLIPattern) == "" {
		var kbctlCmds []string
		for _, c := range trace.CLICalls {
			if isKbctlCommand(c.Command) {
				kbctlCmds = append(kbctlCmds, c.Command)
			}
		}
		if len(kbctlCmds) > 0 {
			return CheckResult{
				Passed: false,
				Reason: fmt.Sprintf("unexpected_cli_call: expected clarification without running kbctl, but executed: %v", kbctlCmds),
			}
		}
		if strings.TrimSpace(trace.FinalOutput) == "" {
			return CheckResult{Reason: "missing_clarification: expected a nonempty reply"}
		}
		return CheckResult{Passed: true, Reason: "no kbctl command executed (clarification case)"}
	}

	// Triggered cases expecting a matching kbctl CLI command with exit code 0.
	pattern := *tc.ExpectedCLIPattern
	rx, err := regexp.Compile(pattern)
	if err != nil {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("invalid_expected_cli_pattern: %v", err),
		}
	}

	if len(trace.CLICalls) == 0 {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("missing_cli_call: expected a command matching /%s/, but no CLI command was executed", pattern),
		}
	}

	var matchedCalls []CLICall
	var executed []string
	for _, call := range trace.CLICalls {
		executed = append(executed, call.Command)
		parts := evalrun.Commands(call.Command)
		if len(parts) > 0 {
			last := parts[len(parts)-1]
			if evalrun.IsKB(last) && rx.MatchString(last) {
				matchedCalls = append(matchedCalls, call)
			}
		}
	}

	if len(matchedCalls) == 0 {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("cli_pattern_mismatch: no executed command matched /%s/; executed: %v", pattern, executed),
		}
	}

	var badExits []string
	for _, m := range matchedCalls {
		if m.ExitCode != nil && *m.ExitCode == 0 {
			return CheckResult{
				Passed: true,
				Reason: fmt.Sprintf("matched command %q exited with code 0", m.Command),
			}
		}
		if m.ExitCode == nil {
			badExits = append(badExits, fmt.Sprintf("%q (exit_code=unknown)", m.Command))
		} else {
			badExits = append(badExits, fmt.Sprintf("%q (exit_code=%d)", m.Command, *m.ExitCode))
		}
	}

	return CheckResult{
		Passed: false,
		Reason: fmt.Sprintf("cli_nonzero_exit: matched command(s) did not exit with code 0: %s", strings.Join(badExits, "; ")),
	}
}

// --- Command & skill detection helpers ---

var (
	exitCodePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)command exited with code\s+(-?\d+)`),
		regexp.MustCompile(`(?i)exit[_\s-]*code\s*[:=]\s*(-?\d+)`),
		regexp.MustCompile(`(?i)exit status\s+(-?\d+)`),
	}
)

func isKbctlCommand(cmd string) bool {
	for _, part := range evalrun.Commands(cmd) {
		if evalrun.IsKB(part) {
			return true
		}
	}
	return false
}

func isSkillToolName(name string) bool {
	switch name {
	case "skill", "load_skill", "use_skill", "activate_skill", "get_skill":
		return true
	default:
		return false
	}
}

func isFileReadToolName(name string) bool {
	switch name {
	case "read", "read_file", "view_file", "open_file", "cat_file", "get_file":
		return true
	default:
		return false
	}
}

func isShellToolName(name string) bool {
	switch name {
	case "bash", "sh", "shell", "run_command", "exec_command", "execute_command", "terminal", "run_shell_command":
		return true
	default:
		return false
	}
}

func pathMatchesSkill(path, skillName, skillPath string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ToLower(strings.ReplaceAll(path, "\\", "/")), "//", "/")
	normTarget := strings.ToLower(strings.ReplaceAll(skillPath, "\\", "/"))
	normSkill := strings.ToLower(skillName)

	if normTarget != "" && strings.HasSuffix(norm, normTarget) {
		return true
	}
	return normSkill != "" && strings.Contains(norm, normSkill+"/skill.md")
}

var skillReader = regexp.MustCompile(`(?i)^(?:cat|type|get-content|gc|more|head|tail|sed|less|bat|read-file)\s+|\.read_(?:text|bytes)\(|\bopen\(`)

func commandReadsSkill(cmd, skillName, skillPath string) bool {
	for _, part := range evalrun.Commands(cmd) {
		if skillReader.MatchString(part) && pathMatchesSkill(part, skillName, skillPath) {
			return true
		}
	}
	return false
}

func matchesSkillRef(m map[string]any, skillName, skillPath string) bool {
	for _, key := range []string{"name", "skill", "skill_name", "path", "file_path", "Path"} {
		val := getString(m, key)
		if strings.EqualFold(strings.TrimSpace(val), skillName) || pathMatchesSkill(val, skillName, skillPath) {
			return true
		}
	}
	return false
}

func extractInputMap(obj map[string]any) map[string]any {
	for _, key := range []string{"input", "arguments", "args", "parameters"} {
		switch v := obj[key].(type) {
		case map[string]any:
			return v
		case string:
			var parsed map[string]any
			if err := json.Unmarshal([]byte(v), &parsed); err == nil {
				return parsed
			}
		}
	}
	return obj
}

func extractToolResultContent(obj map[string]any) string {
	for _, key := range []string{"content", "output", "result", "stdout"} {
		if v, ok := obj[key]; ok {
			s := anyToString(v)
			if s != "" {
				return s
			}
		}
	}
	return ""
}

func parseExitCodeFromText(text string) (int, bool) {
	for _, rx := range exitCodePatterns {
		if m := rx.FindStringSubmatch(text); len(m) == 2 {
			if code, err := strconv.Atoi(m[1]); err == nil {
				return code, true
			}
		}
	}
	return 0, false
}

func extractSkillDescription(skillBody string) string {
	// Extract description from YAML frontmatter if present.
	lines := strings.Split(skillBody, "\n")
	inFM := false
	inDesc := false
	var descLines []string
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "---" {
			if !inFM {
				inFM = true
				continue
			}
			break
		}
		if !inFM {
			continue
		}
		if strings.HasPrefix(line, "description:") {
			inDesc = true
			rest := strings.TrimSpace(strings.TrimPrefix(line, "description:"))
			if rest != "" && rest != ">" && rest != ">-" && rest != "|" && rest != "|-" {
				descLines = append(descLines, rest)
			}
			continue
		}
		if inDesc {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				descLines = append(descLines, strings.TrimSpace(line))
			} else {
				inDesc = false
			}
		}
	}
	if len(descLines) > 0 {
		return strings.Join(descLines, " ")
	}
	return "Query CCNU knowledge base policies, notices, regulations, and campus documents via kbctl CLI."
}

// --- Built-in mock ccnu-kb-service for offline/CI eval runs ---

func startMockKBServer() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, client.RootInfo{
			Service: "ccnu-kb-service",
			Version: "0.2.0-mock",
			AppMode: "full",
			Docs:    "/docs",
			OpenAPI: "/openapi.json",
		})
	})

	mux.HandleFunc("/v1/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, client.HealthResponse{Status: "ok"})
	})

	mux.HandleFunc("/v1/readyz", func(w http.ResponseWriter, r *http.Request) {
		ver := "mock-ok"
		cols := 3
		dir := "/data/delivery"
		writeJSON(w, http.StatusOK, client.ReadyzResponse{
			OK:      true,
			AppMode: "full",
			Checks: map[string]client.ComponentCheck{
				"postgres":     {OK: true, Version: &ver},
				"es":           {OK: true, Version: &ver},
				"qdrant":       {OK: true, Collections: &cols},
				"minio":        {OK: true, Buckets: []string{"ccnu-kb"}},
				"delivery_dir": {OK: true, DeliveryDir: &dir},
			},
		})
	})

	knownAudiences := map[string]bool{
		"本科生": true,
		"研究生": true,
		"博士生": true,
		"教职工": true,
		"全校":  true,
	}

	mux.HandleFunc("/v1/search", func(w http.ResponseWriter, r *http.Request) {
		var req client.SearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, client.ErrorResponse{
				Code:    "validation_error",
				Message: "invalid search json",
			})
			return
		}
		// Mirror real server behavior: unknown audience (e.g. English "undergraduate") silently returns empty items.
		for _, aud := range req.Audiences {
			if !knownAudiences[aud] {
				writeJSON(w, http.StatusOK, client.SearchResponse{
					Items:      []client.SearchItem{},
					VectorUsed: true,
					TookMs:     5,
				})
				return
			}
		}

		pubDate := "2026-03-15"
		nextCur := "eyJwYWdlIjoyfQ=="
		snippet := "华中师范大学相关政策通知摘要片段..."
		pool := "core"
		if len(req.Pools) > 0 {
			pool = req.Pools[0]
		}
		docType := "notice"
		if len(req.DocTypes) > 0 {
			docType = req.DocTypes[0]
		}
		tier := 1
		if req.AuthorityMin != nil {
			tier = *req.AuthorityMin
		}
		writeJSON(w, http.StatusOK, client.SearchResponse{
			Items: []client.SearchItem{
				{
					ID:             "DOC-004049c93f0b2308",
					Title:          "华中师范大学相关管理办法与通知（Mock）",
					Summary:        "模拟返回的华中师范大学知识库检索结果，用于离线评测。",
					URL:            "https://jwc.ccnu.edu.cn/info/mock.htm",
					Snippet:        &snippet,
					PublishedDate:  &pubDate,
					KnowledgePool:  pool,
					DocTypeRefined: docType,
					AuthorityTier:  tier,
					Visibility:     "public",
					Score:          0.95,
				},
			},
			NextCursor: &nextCur,
			VectorUsed: true,
			TookMs:     12,
		})
	})

	mux.HandleFunc("/v1/records/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/records/")
		if id == "" {
			writeJSON(w, http.StatusNotFound, client.ErrorResponse{
				Code:    "not_found",
				Message: "missing doc_id",
			})
			return
		}
		pubDate := "2026-03-15"
		// Build > 8500 runes so chunked reading (--max-chars 4000 --offset-chars 4000) returns real text.
		longContent := strings.Repeat("华中师范大学政策正文内容示例条款。", 600)
		writeJSON(w, http.StatusOK, client.RecordDetail{
			ID:             id,
			Title:          "华中师范大学文档记录 " + id,
			TitleRaw:       "华中师范大学文档记录 " + id,
			Summary:        "文档摘要：模拟华中师范大学知识库记录详情。",
			Content:        longContent,
			URL:            "https://jwc.ccnu.edu.cn/info/" + id + ".htm",
			PublishedDate:  &pubDate,
			KnowledgePool:  "core",
			DocType:        "notice",
			DocTypeRefined: "notice",
			AuthorityTier:  1,
			Visibility:     "public",
			Source:         "jwc",
			Host:           "jwc.ccnu.edu.cn",
			Audience:       []string{"本科生"},
			KeyFacts:       []string{"生效时间：2026年春季学期"},
			Attachments:    []client.AttachmentInfo{},
		})
	})

	return httptest.NewServer(mux)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", "eval-mock-req")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// --- Reporting helpers ---

func printCaseLine(r EvalResult) {
	status := strings.ToUpper(r.Status)
	if r.Status == "passed" {
		status = "PASS"
	} else if r.Status == "failed" {
		status = "FAIL"
	}
	fmt.Printf("[%s] %-6s %-13s trigger=%-5v skill_loaded=%-5v cli_calls=%d (%dms)\n",
		status, r.ID, r.Category, r.ShouldTrigger, r.SkillLoaded, len(r.CLICalls), r.DurationMs)
	for _, reason := range r.FailureReasons {
		fmt.Printf("       -> %s\n", reason)
	}
}

func printSummary(results []EvalResult, outputPath string, counts map[string]int) float64 {
	total := len(results)
	passed := 0
	triggerPassed := 0
	cliPassed := 0

	type catStat struct {
		passed int
		total  int
	}
	byCat := make(map[string]*catStat)

	for _, r := range results {
		if r.Passed {
			passed++
		}
		if r.TriggerCheck.Passed {
			triggerPassed++
		}
		if r.CLICheck.Passed {
			cliPassed++
		}
		st, ok := byCat[r.Category]
		if !ok {
			st = &catStat{}
			byCat[r.Category] = st
		}
		st.total++
		if r.Passed {
			st.passed++
		}
	}

	overallRate := 0.0
	if total > 0 {
		overallRate = float64(passed) * 100.0 / float64(total)
	}

	fmt.Println(strings.Repeat("-", 72))
	fmt.Printf("Eval Results Saved : %s\n", outputPath)
	fmt.Printf("Cases              : passed=%d failed=%d error=%d timeout=%d\n", counts["passed"], counts["failed"], counts["error"], counts["timeout"])
	fmt.Printf("Trigger Check      : %d/%d (%.1f%%)\n", triggerPassed, total, pct(triggerPassed, total))
	fmt.Printf("CLI Check          : %d/%d (%.1f%%)\n", cliPassed, total, pct(cliPassed, total))

	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		st := byCat[c]
		fmt.Printf("  %-16s : %d/%d (%.1f%%)\n", c, st.passed, st.total, pct(st.passed, st.total))
	}

	fmt.Printf("Overall Pass Rate  : %d/%d (%.1f%%)\n", passed, total, overallRate)
	fmt.Println(strings.Repeat("-", 72))
	return overallRate
}

func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(n) * 100.0 / float64(total)
}

// --- General utilities ---

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func getInt(m map[string]any, key string) (int, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t := getString(m, "text"); t != "" {
					parts = append(parts, t)
					continue
				}
			}
			if s := anyToString(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func appendUnique(slice []string, item string) []string {
	for _, existing := range slice {
		if existing == item {
			return slice
		}
	}
	return append(slice, item)
}

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func truncateStr(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}
