package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ccnu-kb-cli/evals/internal/driver"
	"ccnu-kb-cli/internal/evalrun"
)

func main() {
	if code, ok := evalrun.PinnedCLI(); ok {
		os.Exit(code)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, flag.CommandLine, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "[eval] error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, fs *flag.FlagSet, args []string) error {
	cfg, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	return driver.Run(ctx, cfg)
}

func parseFlags(fs *flag.FlagSet, args []string) (driver.Config, error) {
	var cfg driver.Config
	var idsAlias string
	fs.StringVar(&cfg.DatasetPath, "dataset", filepath.Join("evals", "dataset.jsonl"), "Path to dataset JSONL file")
	fs.StringVar(&cfg.RunsDir, "runs-dir", filepath.Join("evals", "runs"), "Batch archive root")
	fs.StringVar(&cfg.RunID, "run-id", "", "Batch ID (default: timestamp and runner)")
	fs.BoolVar(&cfg.Resume, "resume", false, "Resume --run-id, skipping completed assertions")
	fs.IntVar(&cfg.Repeat, "repeat", 1, "Independent rounds for a new batch")
	fs.IntVar(&cfg.Append, "append", 0, "Additional rounds for an existing --run-id")
	fs.BoolVar(&cfg.RetryFailed, "retry-failed", false, "Retry each currently unsuccessful case/round in --run-id")
	fs.StringVar(&cfg.SkillVersion, "skill-version", "", "Optional human-readable skill version (also records content digest)")
	fs.StringVar(&cfg.Compare, "compare", "", "Compare completed run IDs (comma-separated), optionally export JSON with --output")
	fs.StringVar(&cfg.ExportLog, "export-log", "", "Export Markdown iteration log entry for a completed run ID")
	fs.StringVar(&cfg.CompareBase, "compare-base", "", "Optional baseline run ID to compute deltas for --export-log")
	fs.StringVar(&cfg.LogFile, "log-file", "", "Optional Markdown iteration log dashboard file (e.g. evals/ITERATION_LOG.md) to create or prepend")
	fs.StringVar(&cfg.LogDetailsDir, "log-details-dir", "", "Optional directory for per-run Markdown detail files (defaults to <dir-of-log-file>/iterations)")
	fs.StringVar(&cfg.HistoryFile, "history-file", "", "Optional JSONL history index file (e.g. evals/history.jsonl) to append")
	fs.IntVar(&cfg.ReplayRound, "replay-round", 1, "Round to read from a replay source")
	fs.IntVar(&cfg.ReplayAttempt, "replay-attempt", 0, "Attempt to replay (0 selects the latest)")
	fs.StringVar(&cfg.OutputPath, "output", "", "Results JSONL export path (defaults to evals/results.jsonl for evaluation runs)")
	fs.StringVar(&cfg.TracesDir, "traces-dir", "", "Replay source (default: evals/traces), or additional trace export directory")
	fs.StringVar(&cfg.Runner, "runner", "auto", "Execution backend: auto | agy | codex | claude | openai | custom | replay")
	fs.StringVar(&cfg.RunnerCmd, "runner-cmd", "", "Shell command template for --runner custom (use {prompt} placeholder)")
	fs.StringVar(&cfg.Model, "model", "", "Optional model override for the runner")
	fs.StringVar(&cfg.SkillName, "skill-name", "ccnu-kb-cli", "Expected skill name to detect in traces")
	fs.StringVar(&cfg.SkillPath, "skill-path", filepath.Join("skills", "ccnu-kb-cli", "SKILL.md"), "Path to SKILL.md")
	fs.StringVar(&cfg.WorkDir, "workdir", ".", "Workspace root directory for headless execution")
	fs.DurationVar(&cfg.Timeout, "timeout", 120*time.Second, "Timeout per test case")
	fs.IntVar(&cfg.Concurrency, "concurrency", 1, "Number of test cases to execute in parallel")
	fs.StringVar(&cfg.OnlyIDs, "only", "", "Optional comma-separated list of test case IDs to run")
	fs.StringVar(&idsAlias, "ids", "", "Alias for --only: comma-separated list of test case IDs to run")
	fs.IntVar(&cfg.Limit, "limit", 0, "Optional maximum number of selected test cases to run (0 means all)")
	fs.BoolVar(&cfg.MockKBServer, "mock-kb-server", false, "Force kbctl to use a local mock service (excludes --kb-base-url)")
	fs.StringVar(&cfg.KBBaseURL, "kb-base-url", "", "Force kbctl to use this HTTP(S) service base URL (excludes --mock-kb-server)")
	fs.BoolVar(&cfg.AgySkipPermissions, "agy-skip-permissions", false, "Pass --dangerously-skip-permissions when using --runner agy")
	fs.StringVar(&cfg.CodexSandbox, "codex-sandbox", "read-only", "Sandbox mode for --runner codex (read-only|workspace-write|danger-full-access)")
	fs.StringVar(&cfg.OpenAIBaseURL, "openai-base-url", "", "Base URL for --runner openai (defaults to OPENAI_BASE_URL or https://api.openai.com/v1)")
	fs.StringVar(&cfg.OpenAIAPIKey, "openai-api-key", "", "API key for --runner openai (defaults to OPENAI_API_KEY)")
	fs.IntVar(&cfg.MaxTurns, "max-turns", 6, "Max tool-calling turns per test case in --runner openai")
	fs.Float64Var(&cfg.FailUnder, "fail-under", 0, "Exit non-zero if first-attempt pass rate (%) is below this threshold")
	fs.BoolVar(&cfg.SkipJudge, "skip-judge", false, "Skip Layer-2 LLM-as-a-Judge evaluation and run Layer-1 code assertions only")
	fs.StringVar(&cfg.JudgeRunner, "judge-runner", "auto", "LLM Judge backend: auto | codex | claude | agy | openai")
	fs.StringVar(&cfg.JudgeModel, "judge-model", "", "Optional model override for the LLM Judge (falls back to JUDGE_MODEL / OPENAI_MODEL)")
	fs.StringVar(&cfg.JudgePromptPath, "judge-prompt", filepath.Join("evals", "judge_prompt.md"), "Path to LLM Judge prompt template")
	fs.StringVar(&cfg.JudgeBaseURL, "judge-base-url", "", "Base URL for --judge-runner openai (defaults to JUDGE_BASE_URL or OPENAI_BASE_URL)")
	fs.StringVar(&cfg.JudgeAPIKey, "judge-api-key", "", "API key for --judge-runner openai (defaults to JUDGE_API_KEY or OPENAI_API_KEY)")
	fs.DurationVar(&cfg.JudgeTimeout, "judge-timeout", 120*time.Second, "Timeout per LLM Judge call")

	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("unexpected positional argument %q", fs.Arg(0))
	}
	if wasSet(fs, "only") && wasSet(fs, "ids") {
		return cfg, fmt.Errorf("--only and --ids cannot be used together")
	}
	if wasSet(fs, "ids") {
		cfg.OnlyIDs = idsAlias
	}
	if cfg.Limit < 0 {
		return cfg, fmt.Errorf("--limit must be >= 0")
	}
	if wasSet(fs, "kb-base-url") && strings.TrimSpace(cfg.KBBaseURL) == "" {
		return cfg, fmt.Errorf("--kb-base-url requires a service URL")
	}
	if wasSet(fs, "compare") && strings.TrimSpace(cfg.Compare) == "" {
		return cfg, fmt.Errorf("--compare requires at least two run IDs")
	}
	if wasSet(fs, "export-log") && strings.TrimSpace(cfg.ExportLog) == "" {
		return cfg, fmt.Errorf("--export-log requires a run ID")
	}
	for _, dep := range []string{"compare-base", "log-file", "log-details-dir", "history-file"} {
		if wasSet(fs, dep) && strings.TrimSpace(cfg.ExportLog) == "" {
			return cfg, fmt.Errorf("--%s requires --export-log", dep)
		}
	}
	if cfg.Repeat < 1 || cfg.ReplayRound < 1 || cfg.ReplayAttempt < 0 || cfg.Append <= 0 && wasSet(fs, "append") {
		return cfg, fmt.Errorf("invalid round or attempt count")
	}
	if wasSet(fs, "repeat") && (cfg.Resume || cfg.RetryFailed || cfg.Append > 0) {
		return cfg, fmt.Errorf("--repeat is for new batches only")
	}
	if cfg.Compare != "" {
		var conflict string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "compare", "runs-dir", "output":
			default:
				conflict = f.Name
			}
		})
		if conflict != "" {
			return cfg, fmt.Errorf("--compare is incompatible with --%s", conflict)
		}
	} else if cfg.ExportLog != "" {
		var conflict string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "export-log", "compare-base", "runs-dir", "output", "log-file", "log-details-dir", "history-file", "skill-version":
			default:
				conflict = f.Name
			}
		})
		if conflict != "" {
			return cfg, fmt.Errorf("--export-log is incompatible with --%s", conflict)
		}
	} else if !wasSet(fs, "output") {
		cfg.OutputPath = filepath.Join(filepath.Dir(cfg.DatasetPath), "results.jsonl")
	}
	if cfg.OpenAIBaseURL == "" {
		cfg.OpenAIBaseURL = strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
		if cfg.OpenAIBaseURL == "" {
			cfg.OpenAIBaseURL = "https://api.openai.com/v1"
		}
	}
	if cfg.OpenAIAPIKey == "" {
		cfg.OpenAIAPIKey = os.Getenv("OPENAI_API_KEY")
	}
	return cfg, nil
}

func wasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}
