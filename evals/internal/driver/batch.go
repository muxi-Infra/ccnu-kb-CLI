// Package driver executes batches, evaluates traces and writes resumable results.
package driver

import (
	"context"
	"encoding/json"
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
	if err := cfg.validateExport(); err != nil {
		return err
	}
	if cfg.Compare != "" {
		return compareRuns(cfg)
	}
	if cfg.ExportLog != "" {
		return exportIterationLog(cfg)
	}
	cases, err := cfg.prepare()
	if err != nil {
		return err
	}
	if cfg.Runner == "replay" {
		if err := cfg.indexReplay(); err != nil {
			return err
		}
	}
	manifest, err := batchManifest(cfg, cases)
	if err != nil {
		return err
	}
	dir, err := evalrun.OpenBatch(cfg.RunsDir, cfg.RunID, cfg.existing(), manifest)
	if err != nil {
		return err
	}
	lock, err := evalrun.LockBatch(dir)
	if err != nil {
		return fmt.Errorf("cannot lock batch %s (another process may be running): %w", dir, err)
	}
	defer lock.Close()
	fmt.Printf("[eval] run-id=%s runner=%s cases=%d concurrency=%d dir=%s\n", filepath.Base(dir), cfg.Runner, len(cases), cfg.Concurrency, dir)
	if cfg.SkipJudge || cfg.JudgeRunner != "" {
		PrintJudgeEnvSummary(cfg, cfg.judgeEnvInfo)
	}
	cfg.RunID = filepath.Base(dir)
	h, pending, err := openHistory(dir, cfg, cases)
	if err != nil {
		return err
	}
	fmt.Printf("[eval] rounds=%d recorded=%d pending=%d\n", h.plan.Rounds, len(h.rows), len(pending))
	if len(pending) > 0 {
		if cfg.MockKBServer && cfg.Runner != "replay" {
			srv := startMockKBServer()
			defer srv.Close()
			cfg.mockURL = srv.URL
		}
		if err := h.runPending(ctx, cfg, pending); err != nil {
			return err
		}
	}
	return h.finish(cfg, manifest)
}

func batchManifest(cfg Config, cases []TestCase) (evalrun.Manifest, error) {
	data, err := os.ReadFile(cfg.DatasetPath)
	if err != nil {
		return evalrun.Manifest{}, err
	}
	m := evalrun.Manifest{
		Version: 4, SkillVersion: cfg.SkillVersion, Runner: cfg.Runner, Model: cfg.Model,
		Dataset: evalrun.Digest(data), SkillName: cfg.SkillName, Mock: cfg.MockKBServer,
		Timeout: cfg.Timeout, MaxTurns: cfg.MaxTurns, Sandbox: cfg.CodexSandbox, SkipPermissions: cfg.AgySkipPermissions,
		SkipJudge: cfg.SkipJudge, JudgeRunner: cfg.JudgeRunner, JudgeModel: cfg.JudgeModel, JudgePrompt: cfg.judgePromptDigest,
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
	// Distinguish a pinned URL from the same URL used as a CLI default.
	var backend any = os.Getenv("CCNU_KB_BASE_URL")
	if cfg.KBBaseURL != "" {
		backend = cfg.kbEndpoint()
	}
	settingItems := []any{cfg.WorkDir, cfg.SkillPath, cfg.RunnerCmd, cfg.OpenAIBaseURL, cfg.TracesDir, backend, cfg.ReplayRound, cfg.ReplayAttempt}
	if !cfg.SkipJudge && cfg.JudgeRunner != "" {
		settingItems = append(settingItems, cfg.JudgeBaseURL, cfg.JudgeTimeout)
	}
	settings, _ := json.Marshal(settingItems)
	m.Settings = evalrun.Digest(settings)
	return m, nil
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

func (cfg Config) validateExport() error {
	root := cfg.RunsDir
	if root == "" {
		if cfg.Compare != "" || cfg.ExportLog != "" {
			root = filepath.Join("evals", "runs")
		} else {
			root = filepath.Join(filepath.Dir(cfg.DatasetPath), "runs")
		}
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	targets := []struct {
		flag string
		path string
	}{
		{"--output", cfg.OutputPath},
		{"--log-file", cfg.LogFile},
		{"--history-file", cfg.HistoryFile},
	}
	if cfg.ExportLog != "" {
		detailsDir := strings.TrimSpace(cfg.LogDetailsDir)
		flagName := "--log-details-dir"
		if detailsDir == "" && cfg.LogFile != "" {
			detailsDir = filepath.Join(filepath.Dir(cfg.LogFile), defaultDetailsDirName)
			flagName = "--log-file"
		}
		if detailsDir != "" {
			targets = append(targets, struct {
				flag string
				path string
			}{flagName, filepath.Join(detailsDir, strings.TrimSpace(cfg.ExportLog)+".md")})
		}
	}
	for _, target := range targets {
		if target.path == "" {
			continue
		}
		path, err := filepath.Abs(target.path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absRoot, path)
		if err == nil && filepath.IsLocal(rel) && filepath.Dir(rel) != "." {
			switch strings.ToLower(filepath.Base(rel)) {
			case "results.jsonl", "summary.json", "config.json", "plan.json", ".lock":
				return fmt.Errorf("%s would overwrite batch metadata: %s", target.flag, path)
			}
			components := strings.Split(filepath.ToSlash(rel), "/")
			if len(components) > 1 && strings.EqualFold(components[1], "traces") {
				return fmt.Errorf("%s would overwrite a batch trace: %s", target.flag, path)
			}
		}
	}
	return nil
}
