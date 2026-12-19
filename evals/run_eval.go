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
	if code, ok := evalrun.MockCLI(); ok {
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
	fs.StringVar(&cfg.DatasetPath, "dataset", filepath.Join("evals", "dataset.jsonl"), "Path to dataset JSONL file")
	fs.StringVar(&cfg.RunsDir, "runs-dir", filepath.Join("evals", "runs"), "Batch archive root")
	fs.StringVar(&cfg.RunID, "run-id", "", "Batch ID (default: timestamp and runner)")
	fs.BoolVar(&cfg.Resume, "resume", false, "Resume --run-id, skipping completed assertions")
	fs.StringVar(&cfg.OutputPath, "output", "", "Optional additional results JSONL export")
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
	fs.BoolVar(&cfg.MockKBServer, "mock-kb-server", false, "Start a local mock ccnu-kb-service and set CCNU_KB_BASE_URL for kbctl calls")
	fs.BoolVar(&cfg.AgySkipPermissions, "agy-skip-permissions", false, "Pass --dangerously-skip-permissions when using --runner agy")
	fs.StringVar(&cfg.CodexSandbox, "codex-sandbox", "read-only", "Sandbox mode for --runner codex (read-only|workspace-write|danger-full-access)")
	fs.StringVar(&cfg.OpenAIBaseURL, "openai-base-url", "", "Base URL for --runner openai (defaults to OPENAI_BASE_URL or https://api.openai.com/v1)")
	fs.StringVar(&cfg.OpenAIAPIKey, "openai-api-key", "", "API key for --runner openai (defaults to OPENAI_API_KEY)")
	fs.IntVar(&cfg.MaxTurns, "max-turns", 6, "Max tool-calling turns per test case in --runner openai")
	fs.Float64Var(&cfg.FailUnder, "fail-under", 0, "Exit non-zero if overall pass rate (%) is strictly below this threshold")
	if err := fs.Parse(args); err != nil {
		return cfg, err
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
