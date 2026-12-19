// Package driver executes batches, evaluates traces and writes resumable results.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

// Run executes the selected cases and keeps the batch locked from recovery
// through the final report. The caller owns cancellation and signal handling.
func Run(ctx context.Context, cfg Config) error {
	cases, err := cfg.prepare()
	if err != nil {
		return err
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
	if cfg.Resume {
		if err := restoreResults(dir, path, cases, results); err != nil {
			return err
		}
	}
	// Compact away retryable failures and any partial trailing record before appending.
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
	return finishBatch(cfg, dir, path, results)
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
		path := cfg.skillFile()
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

func restoreResults(dir, path string, cases []TestCase, results []EvalResult) error {
	indices := make(map[string]int, len(cases))
	for i, tc := range cases {
		indices[tc.ID] = i
	}
	seen := map[string]bool{}
	return evalrun.ReadJournal(path, func(r EvalResult) error {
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
