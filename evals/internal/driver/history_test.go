package driver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccnu-kb-cli/internal/evalrun"
)

func mustRun(t *testing.T, cfg Config) {
	t.Helper()
	if err := Run(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

func readJSON[T any](t *testing.T, path string) T {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRepeatAppendAndInterruptedRetry(t *testing.T) {
	cfg := replayConfig(t)
	cfg.OnlyIDs = "nc-01"
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	source := Trace{Runner: "codex", FinalOutput: "long-output", RawTrace: "long-raw", CLICalls: []CLICall{{Command: "go test", Stdin: "long-input", Stdout: "long-stdout", Stderr: "long-stderr", ExitCode: intPtr(0)}}}
	save := func(fail bool) {
		source.SkillLoaded = fail
		if err := saveTraceFile(cfg.TracesDir, cfg.OnlyIDs, source); err != nil {
			t.Fatal(err)
		}
	}
	save(false)
	cfg.Repeat = 2
	mustRun(t, cfg)
	cfg.Repeat = 0
	cfg.Append = 2
	save(true)
	mustRun(t, cfg)
	cfg.Append = 0
	cfg.Resume = true
	mustRun(t, cfg)
	before, err := os.ReadFile(filepath.Join(dir, "results.jsonl"))
	if err != nil || strings.Contains(string(before), "long-") {
		t.Fatal("result retained trace payload", err)
	}
	if rows := readResults(t, dir); len(rows) != 4 {
		t.Fatal(rows)
	}
	cfg.Resume = false
	cfg.RetryFailed = true
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Run(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil {
		t.Fatal("retried an incomplete plan")
	}
	save(false)
	cfg.RetryFailed = false
	cfg.Resume = true
	mustRun(t, cfg)
	mustRun(t, cfg)
	rows := readResults(t, dir)
	after, err := os.ReadFile(filepath.Join(dir, "results.jsonl"))
	if err != nil || !strings.HasPrefix(string(after), string(before)) || len(rows) != 6 {
		t.Fatal("journal changed", err, len(rows))
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.TracePath] || r.Attempt == 2 && (r.RepeatIndex < 3 || r.ExecutionReason != "retry") || r.Attempt == 1 && r.RepeatIndex > 1 && r.ExecutionReason != "repeat" {
			t.Fatal(r)
		}
		seen[r.TracePath] = true
		data, err := os.ReadFile(filepath.Join(dir, r.TracePath))
		if err != nil || r.TraceSHA256 != evalrun.Digest(data) || !strings.Contains(string(data), "long-raw") {
			t.Fatal(r, err)
		}
	}
	s := readJSON[summary](t, filepath.Join(dir, "summary.json"))
	if s.Total != 4 || s.Retries != 2 || s.FirstRate != 50 || s.FinalRate != 100 || s.Stability["unstable"] != 1 || s.Cases[0].FirstRate != 50 || s.Failures["false_trigger"] != 2 {
		t.Fatalf("%+v", s)
	}
	// Replaying a batch can target the original failure or the latest success.
	replay := cfg
	replay.Resume = false
	replay.TracesDir = filepath.Join(dir, "traces")
	replay.ReplayRound = 3
	for i, id := range []string{"latest", "initial"} {
		replay.RunID = id
		replay.ReplayAttempt = i
		mustRun(t, replay)
		if r := readResults(t, filepath.Join(cfg.RunsDir, id))[0]; r.Passed != (i == 0) {
			t.Fatal(r)
		}
	}
	// Standalone nested traces work without a source journal.
	if tr := runReplay(replay, TestCase{ID: cfg.OnlyIDs}); !tr.SkillLoaded {
		t.Fatal(tr)
	}
}
func TestCompareBatches(t *testing.T) {
	cfg := replayConfig(t)
	cfg.OnlyIDs = "nc-01"
	cfg.Model, cfg.SkillVersion = "m1", "v1"
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	source := Trace{Runner: "codex", FinalOutput: "answer", SkillLoaded: true}
	if err := saveTraceFile(cfg.TracesDir, cfg.OnlyIDs, source); err != nil {
		t.Fatal(err)
	}
	mustRun(t, cfg)
	source.SkillLoaded = false
	if err := saveTraceFile(cfg.TracesDir, cfg.OnlyIDs, source); err != nil {
		t.Fatal(err)
	}
	cfg.Append = 1
	mustRun(t, cfg)
	cfg.Append = 0
	cfg.RunID = "batch-2"
	cfg.Model, cfg.SkillVersion = "m2", "v2"
	mustRun(t, cfg)
	cmp := Config{RunsDir: cfg.RunsDir, Compare: "batch-1,batch-2", OutputPath: filepath.Join(cfg.RunsDir, "compare.json")}
	mustRun(t, cmp)
	runs := readJSON[[]comparison](t, cmp.OutputPath)
	if len(runs) != 2 || runs[1].Delta != 50 || runs[1].CaseDeltas["nc-01"] != 50 || runs[1].Summary.SkillVersion != "v2" || runs[0].Summary.Model != "m1" {
		t.Fatal(runs)
	}
	cmp.OutputPath = filepath.Join(dir, "results.jsonl")
	if err := Run(t.Context(), cmp); err == nil {
		t.Fatal("overwriting original journal allowed")
	}
	cmp.OutputPath = ""
	cfg.OnlyIDs = "hp-09"
	cfg.RunID = "other"
	if err := saveTraceFile(cfg.TracesDir, cfg.OnlyIDs, source); err != nil {
		t.Fatal(err)
	}
	mustRun(t, cfg)
	for _, ids := range []string{"batch-1,other", "batch-1,batch-1", "../batch-1,batch-2", "batch-1"} {
		cmp.Compare = ids
		if err := Run(t.Context(), cmp); err == nil {
			t.Errorf("compared %q", ids)
		}
	}
}

func TestArchiveIntegrity(t *testing.T) {
	cfg := replayConfig(t)
	cfg.OnlyIDs = "nc-01"
	if err := saveTraceFile(cfg.TracesDir, cfg.OnlyIDs, Trace{Runner: "codex", FinalOutput: "saved"}); err != nil {
		t.Fatal(err)
	}
	mustRun(t, cfg)
	dir := filepath.Join(cfg.RunsDir, cfg.RunID)
	rows := readResults(t, dir)
	path := filepath.Join(dir, rows[0].TracePath)
	cfg.Resume = true
	if err := os.WriteFile(path, []byte(`{"runner":"codex","final_output":"changed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatal(err)
	}
	bad := []byte("{")
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	rows[0].TraceSHA256 = evalrun.Digest(bad)
	if err := writeResults(filepath.Join(dir, "results.jsonl"), rows); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "invalid archived trace") {
		t.Fatal(err)
	}
	if len(readResults(t, dir)) != 1 {
		t.Fatal("rewrote corrupt batch")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), cfg); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestSkillVersionAndDigest(t *testing.T) {
	cfg := replayConfig(t)
	cfg.Runner = "openai"
	cfg.SkillPath = filepath.Join(t.TempDir(), "SKILL.md")
	cfg.SkillVersion = "v1"
	cfg.Model = "test-model"
	cases := []TestCase{{ID: "a"}}
	for _, data := range []string{"first version", "edited skill"} {
		if err := os.WriteFile(cfg.SkillPath, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		m, err := batchManifest(cfg, cases)
		if err != nil {
			t.Fatal(err)
		}
		if m.Skill != evalrun.Digest([]byte(data)) || m.SkillVersion != cfg.SkillVersion || m.Model != cfg.Model {
			t.Fatal(m)
		}
		if _, err := evalrun.OpenBatch(cfg.RunsDir, cfg.RunID, data == "edited skill", m); (err != nil) != (data == "edited skill") {
			t.Fatalf("skill change mismatch: %v", err)
		}
	}
}
