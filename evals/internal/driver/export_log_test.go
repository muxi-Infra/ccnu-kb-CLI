package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccnu-kb-cli/internal/evalrun"
)

func TestEfficiencyMetricsAndLegacyHydration(t *testing.T) {
	s := summary{
		Cases: []caseSummary{{ID: "hp-01"}, {ID: "hp-02"}, {ID: "nc-01"}, {ID: "ec-01"}},
	}
	firsts := []EvalResult{
		{
			ID:          "hp-01",
			Status:      "passed",
			Passed:      true,
			ExpectedCLI: &ExpectedCLI{Subcommand: "search"},
			CLICalls:    make([]CLICall, 10),
			DurationMs:  50000,
			JudgeCheck:  &JudgeResult{Status: "passed", Passed: true, DurationMs: 10000},
		},
		{
			ID:          "hp-02",
			Status:      "passed",
			Passed:      true,
			ExpectedCLI: &ExpectedCLI{Subcommand: "record"},
			CLICalls:    make([]CLICall, 4),
			DurationMs:  30000,
			JudgeCheck:  &JudgeResult{Status: "passed", Passed: true, DurationMs: 6000},
		},
		{
			ID:         "nc-01",
			Status:     "passed",
			Passed:     true,
			CLICalls:   nil,
			DurationMs: 4000,
			JudgeCheck: &JudgeResult{Status: "skipped", Reason: "use_judge=false"},
		},
		{
			ID:         "ec-01",
			Status:     "failed",
			FailureType: "unexpected_cli_call",
			CLICalls:   make([]CLICall, 2),
			DurationMs: 16000,
			JudgeCheck: &JudgeResult{Status: "skipped", Reason: "layer1 failed"},
		},
	}
	applyFirstAttemptEfficiency(&s, firsts)

	if s.TotalCLICalls != 16 || s.AvgCLICalls != 4.0 || s.AvgCLICallsExpected != 7.0 {
		t.Fatalf("unexpected CLI call stats: total=%d avg=%.2f expAvg=%.2f", s.TotalCLICalls, s.AvgCLICalls, s.AvgCLICallsExpected)
	}
	if s.MaxCLICalls != 10 || s.MaxCLICallsCase != "hp-01" {
		t.Fatalf("unexpected max CLI calls: %d (%s)", s.MaxCLICalls, s.MaxCLICallsCase)
	}
	// Durations sorted: [4000, 16000, 30000, 50000] -> P50 = (16000+30000)/2 = 23000
	if s.TotalDurationMs != 100000 || s.AvgDurationMs != 25000 || s.P50DurationMs != 23000 || s.MaxDurationMs != 50000 || s.MaxDurationCase != "hp-01" {
		t.Fatalf("unexpected duration stats: total=%d avg=%.1f p50=%d max=%d (%s)", s.TotalDurationMs, s.AvgDurationMs, s.P50DurationMs, s.MaxDurationMs, s.MaxDurationCase)
	}
	// Agent durations: 40000 + 24000 + 4000 + 16000 = 84000 -> avg = 21000
	// Judge durations (2 executed): 10000 + 6000 = 16000 -> avg = 8000
	if s.AvgAgentDurationMs != 21000 || s.AvgJudgeDurationMs != 8000 {
		t.Fatalf("unexpected agent/judge avg: agent=%.1f judge=%.1f", s.AvgAgentDurationMs, s.AvgJudgeDurationMs)
	}

	// Verify legacy summary.json without efficiency fields works in --compare even without results.jsonl.
	runsDir := filepath.Join(t.TempDir(), "runs")
	legacyA := summary{
		RunID: "legacy-a", Runner: "codex", Dataset: "sha-ds", Rounds: 1, Total: 1,
		FirstRate: 50, FinalRate: 50,
		Cases: []caseSummary{{ID: "hp-01", First: []string{"failed"}, Final: []string{"failed"}}},
	}
	legacyB := legacyA
	legacyB.RunID = "legacy-b"
	legacyB.FirstRate = 100
	legacyB.FinalRate = 100
	legacyB.Cases = []caseSummary{{ID: "hp-01", First: []string{"passed"}, Final: []string{"passed"}}}
	for _, item := range []summary{legacyA, legacyB} {
		if err := evalrun.WriteJSON(filepath.Join(runsDir, item.RunID, "summary.json"), item); err != nil {
			t.Fatal(err)
		}
	}
	// Add results.jsonl only to legacy-b to verify hydration from journal.
	journalRow := EvalResult{
		RepeatIndex: 1, Attempt: 1, ID: "hp-01", Status: "passed", Passed: true,
		ExpectedCLI: &ExpectedCLI{Subcommand: "search"},
		CLICalls:    make([]CLICall, 3), DurationMs: 12000,
		JudgeCheck: &JudgeResult{Status: "passed", Passed: true, DurationMs: 4000},
	}
	if err := writeResults(filepath.Join(runsDir, "legacy-b", "results.jsonl"), []EvalResult{journalRow}); err != nil {
		t.Fatal(err)
	}
	cmpOut := filepath.Join(runsDir, "cmp.json")
	mustRun(t, Config{RunsDir: runsDir, Compare: "legacy-a,legacy-b", OutputPath: cmpOut})
	compared := readJSON[[]comparison](t, cmpOut)
	if len(compared) != 2 || compared[1].Delta != 50 || compared[1].AvgCLICallsExpDelta != 3 || compared[1].AvgAgentMsDelta != 8000 {
		t.Fatalf("unexpected legacy comparison: %+v", compared)
	}
}

func TestExportIterationLogAndHistory(t *testing.T) {
	cfg := replayConfig(t)
	cfg.RunID = "20261225-base"
	cfg.Model = "m-base"
	code0 := 0
	if err := saveTraceFile(cfg.TracesDir, "hp-09", Trace{
		Runner: "codex", SkillLoaded: false, FinalOutput: "missed skill",
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveTraceFile(cfg.TracesDir, "nc-01", Trace{
		Runner: "codex", FinalOutput: "ok negative",
	}); err != nil {
		t.Fatal(err)
	}
	mustRun(t, cfg)

	cfg.RunID = "20261226-v2"
	cfg.Model = "m-base"
	cfg.SkillVersion = "v1.1"
	if err := saveTraceFile(cfg.TracesDir, "hp-09", Trace{
		Runner: "codex", SkillLoaded: true, SkillEvidence: []string{"load_skill:ccnu-kb-cli"},
		CLICalls: []CLICall{{Command: "kbctl ready", ExitCode: &code0}}, FinalOutput: "ready",
	}); err != nil {
		t.Fatal(err)
	}
	mustRun(t, cfg)

	root := filepath.Dir(cfg.RunsDir)
	logPath := filepath.Join(root, "ITERATION_LOG.md")
	histPath := filepath.Join(root, "history.jsonl")
	snippetPath := filepath.Join(root, "snippet.md")

	// 1. Export baseline run (creates ITERATION_LOG.md and history.jsonl, using --skill-version fallback).
	mustRun(t, Config{
		RunsDir:      cfg.RunsDir,
		ExportLog:    "20261225-base",
		SkillVersion: "v1.0",
		LogFile:      logPath,
		HistoryFile:  histPath,
		OutputPath:   snippetPath,
	})
	// 2. Export second run with --compare-base (prepends in ITERATION_LOG.md, appends in history.jsonl).
	mustRun(t, Config{
		RunsDir:     cfg.RunsDir,
		ExportLog:   "20261226-v2",
		CompareBase: "20261225-base",
		LogFile:     logPath,
		HistoryFile: histPath,
	})

	mdRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdRaw)
	idxNew := strings.Index(md, "| `20261226-v2` |")
	idxBase := strings.Index(md, "| `20261225-base` |")
	if idxNew < 0 || idxBase < 0 || idxNew > idxBase {
		t.Fatalf("expected newest run prepended in dashboard:\n%s", md)
	}
	secNew := strings.Index(md, "## [2026-12-26] v1.1")
	secBase := strings.Index(md, "## [2026-12-25] v1.0")
	if secNew < 0 || secBase < 0 || secNew > secBase {
		t.Fatalf("expected newest section prepended in details:\n%s", md)
	}
	if !strings.Contains(md, "100.0% (+50.0 pp)") || !strings.Contains(md, "`hp-09`") {
		t.Fatalf("missing delta or failed case in markdown:\n%s", md)
	}
	if !strings.Contains(md, "| `hp-09` | `failed` / `trigger_miss` | 0 | 0.0s | 0.0s | 待确认 (Skill 提示词) | 待填写 |") {
		t.Fatalf("expected clean placeholder in attribution table:\n%s", md)
	}

	var entries []HistoryEntry
	if err := evalrun.ReadJournal(histPath, func(e HistoryEntry) error {
		entries = append(entries, e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].RunID != "20261225-base" || entries[1].RunID != "20261226-v2" {
		t.Fatalf("unexpected history entries: %+v", entries)
	}
	if entries[1].FirstDeltaPP == nil || *entries[1].FirstDeltaPP != 50 || entries[1].TotalCLICalls != 1 || entries[1].AvgCLICallsExpected != 1 {
		t.Fatalf("unexpected delta/CLI metrics in history entry: %+v", entries[1])
	}

	// 3. Reject duplicate export without modifying files.
	if err := Run(t.Context(), Config{RunsDir: cfg.RunsDir, ExportLog: "20261226-v2", LogFile: logPath}); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Fatalf("expected duplicate log error, got %v", err)
	}
	if err := Run(t.Context(), Config{RunsDir: cfg.RunsDir, ExportLog: "20261226-v2", HistoryFile: histPath}); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Fatalf("expected duplicate history error, got %v", err)
	}

	// 4. Reject overwriting batch metadata via --log-file or --history-file.
	protectedSummary := filepath.Join(cfg.RunsDir, "20261225-base", "summary.json")
	if err := Run(t.Context(), Config{RunsDir: cfg.RunsDir, ExportLog: "20261225-base", LogFile: protectedSummary}); err == nil || !strings.Contains(err.Error(), "--log-file would overwrite") {
		t.Fatalf("expected overwrite protection for --log-file, got %v", err)
	}
}
