package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ccnu-kb-cli/internal/evalrun"
)

func replayConfig(t *testing.T) Config {
	t.Helper()
	root := t.TempDir()
	return Config{Runner: "replay", RunsDir: filepath.Join(root, "runs"), RunID: "batch-1", DatasetPath: "../../dataset_cli_spec.jsonl", TracesDir: filepath.Join(root, "source"), OnlyIDs: "hp-09,nc-01", Concurrency: 2, SkillName: "ccnu-kb-cli", SkipJudge: true}
}

func readResults(t *testing.T, dir string) []EvalResult {
	t.Helper()
	var rows []EvalResult
	if err := evalrun.ReadJournal(filepath.Join(dir, "results.jsonl"), func(r EvalResult) error { rows = append(rows, r); return nil }); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestBatchResumeAndRetry(t *testing.T) {
	cfg := replayConfig(t)
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	if err := saveTraceFile(cfg.TracesDir, "nc-01", Trace{Runner: "codex", FinalOutput: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "execution errors") {
		t.Fatalf("expected missing case error: %v", err)
	}
	for _, file := range []string{"config.json", "results.jsonl", "summary.json", "plan.json", "traces/hp-09/001-001.json", "traces/nc-01/001-001.json"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("overwrote an existing batch")
	}
	cfg.Resume = true
	cfg.Concurrency = 1
	if err := saveTraceFile(cfg.TracesDir, "nc-01", Trace{Runner: "codex", FinalOutput: "changed"}); err != nil {
		t.Fatal(err)
	}
	if err := saveTraceFile(cfg.TracesDir, "hp-09", Trace{Runner: "codex", SkillLoaded: true, CLICalls: []CLICall{{Command: "kbctl ready", ExitCode: intPtr(0)}}}); err != nil {
		t.Fatal(err)
	}
	cfg.FailUnder = 100
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "first-attempt") {
		t.Fatalf("retry masked the initial error: %v", err)
	}
	rows := readResults(t, dir)
	if len(rows) != 3 || rows[2].ID != "hp-09" || rows[2].Attempt != 2 || !rows[2].Passed {
		t.Fatal(rows)
	}
	data, err := os.ReadFile(filepath.Join(dir, "traces/nc-01/001-001.json"))
	if err != nil || !strings.Contains(string(data), "original") {
		t.Fatalf("original trace lost: %v", err)
	}
	cfg.FailUnder = 0
	cfg.Model = "another"
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("wrong model accepted: %v", err)
	}
	cfg.Model = ""
	cfg.OnlyIDs = "nc-01"
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("wrong cases accepted")
	}
	cfg.RunID = ""
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("resume without ID accepted")
	}
}

func TestKBBaseURLBatchIdentity(t *testing.T) {
	cfg := replayConfig(t)
	cfg.Runner = "codex"
	const baseURL = "https://kb.example.org/api"
	manifest := func(addr string) evalrun.Manifest {
		t.Helper()
		cfg.KBBaseURL = addr
		cases, err := cfg.prepare()
		if err != nil {
			t.Fatal(err)
		}
		m, err := batchManifest(cfg, cases)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	t.Setenv("CCNU_KB_BASE_URL", baseURL)
	if _, err := evalrun.OpenBatch(cfg.RunsDir, cfg.RunID, false, manifest(baseURL)); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"", baseURL + "/other"} {
		if _, err := evalrun.OpenBatch(cfg.RunsDir, cfg.RunID, true, manifest(addr)); err == nil || !strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("expected mismatch for %q, got %v", addr, err)
		}
	}
	t.Setenv("CCNU_KB_BASE_URL", "http://localhost:8000")
	if _, err := evalrun.OpenBatch(cfg.RunsDir, cfg.RunID, true, manifest(baseURL+"/")); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedBatch(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			cancel()
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"response"}}]}`)
	}))
	defer srv.Close()
	cfg := replayConfig(t)
	cfg.Runner = "openai"
	cfg.SkillPath = "../../../skills/ccnu-kb-cli/SKILL.md"
	cfg.OpenAIBaseURL = srv.URL
	cfg.OpenAIAPIKey = "fake-token-not-for-logs"
	cfg.Concurrency = 1
	cfg.Timeout = time.Second * 10
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	if err := Run(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	rows := readResults(t, dir)
	if len(rows) != 1 || rows[0].Status != "failed" || rows[0].ID != "hp-09" {
		t.Fatal(rows)
	}
	f, err := os.OpenFile(filepath.Join(dir, "results.jsonl"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":"nc-`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Resume = true
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	rows = readResults(t, dir)
	if len(rows) != 2 || rows[0].Status != "failed" || !rows[1].Passed || calls.Load() != 3 {
		t.Fatalf("calls=%d, rows=%v", calls.Load(), rows)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil || strings.Contains(string(raw), cfg.OpenAIAPIKey) {
		t.Fatal("missing config or leaked credential")
	}
	raw, err = os.ReadFile(filepath.Join(dir, "summary.json"))
	var summary struct {
		Total  int
		Counts map[string]int
	}
	if err != nil || json.Unmarshal(raw, &summary) != nil || summary.Total != 2 || summary.Counts["failed"] != 1 || summary.Counts["passed"] != 1 {
		t.Fatal("bad summary", string(raw))
	}
	cfg.FailUnder = 100
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("resumed failed assertions ignored")
	}
}

func TestRejectBrokenInput(t *testing.T) {
	cfg := replayConfig(t)
	if err := os.MkdirAll(cfg.TracesDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"runner":`, `{}`, `null`, `{"runner":"replay"}`} {
		if err := os.WriteFile(filepath.Join(cfg.TracesDir, "nc-01.json"), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		tc := TestCase{ID: "nc-01"}
		if r := EvaluateCase(tc, runReplay(cfg, tc), "kb"); r.Passed || r.Status != "error" {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := filterCases([]TestCase{{ID: "ok"}}, "ok,typo", 0); err == nil {
		t.Fatal("accepted typo")
	}
	for _, id := range []string{"../outside", "a/b", "a\\b", "..", ""} {
		if evalrun.ValidID(id) {
			t.Fatalf("unsafe ID %q", id)
		}
	}
	for _, bad := range []string{"{\"id\":\"a\"}\n{\"id\":\"A\"}", `{"id":"../outside"}`, `{"id":"ok","category":"happy_path","input":"x","should_trigger":true,"expected_cli":{"subcommand":"unknown"},"use_judge":true,"grading_criteria":"c"}`} {
		path := filepath.Join(t.TempDir(), "dataset.jsonl")
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadDataset(path); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestCommitErrorAndJournalCorruption(t *testing.T) {
	cfg := replayConfig(t)
	cfg.OnlyIDs = "nc-01"
	if err := saveTraceFile(cfg.TracesDir, "nc-01", Trace{Runner: "codex", FinalOutput: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	path := filepath.Join(dir, "results.jsonl")
	cfg.Resume = true
	if err := os.WriteFile(path, []byte("bad line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("bad journal accepted: %v", err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("accepted a truncated completed batch")
	}
	if err := os.Remove(filepath.Join(dir, "summary.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "blocked"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "traces"), filepath.Join(dir, "blocked", "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traces"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "commit case") {
		t.Fatalf("missing write error: %v", err)
	}
	if rows := readResults(t, dir); len(rows) != 0 {
		t.Fatalf("committed after failure: %v", rows)
	}
}

func TestResumeLockAndTimeout(t *testing.T) {
	cfg := replayConfig(t)
	cfg.OnlyIDs = "nc-01"
	if err := saveTraceFile(cfg.TracesDir, "nc-01", Trace{Runner: "codex", RunnerError: "timeout after 2m", RunnerExitCode: -1}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("timeout did not fail batch")
	}
	if rows := readResults(t, dir); len(rows) != 1 || rows[0].Status != "timeout" {
		t.Fatal(rows)
	}
	cfg.Resume = true
	lock, err := evalrun.LockBatch(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = Run(t.Context(), cfg)
	if closeErr := lock.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err == nil || !strings.Contains(err.Error(), "cannot lock batch") {
		t.Fatalf("concurrent resume: %v", err)
	}
	if err := saveTraceFile(cfg.TracesDir, "nc-01", Trace{Runner: "codex", FinalOutput: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if rows := readResults(t, dir); len(rows) != 2 || rows[0].Status != "timeout" || !rows[1].Passed {
		t.Fatal(rows)
	}
}
