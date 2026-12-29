package main

import (
	"bytes"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	"ccnu-kb-cli/evals/internal/driver"
	"ccnu-kb-cli/internal/evalrun"
)

func TestBatchFlags(t *testing.T) {
	for _, args := range [][]string{{"--compare", ""}, {"--compare", "a,", "b"}, {"--run-id", "x", "--append", "2", "--resume"}, {"--retry-failed"}, {"--run-id", "x", "--resume", "--retry-failed"}} {
		if err := run(t.Context(), flag.NewFlagSet("eval", flag.ContinueOnError), args); err == nil {
			t.Error(args)
		}
	}
	for _, args := range [][]string{{"--repeat", "0"}, {"--resume", "--repeat", "1"}, {"--append", "0"}, {"--compare", "a,b", "--only", "hp-01"}, {"--replay-round", "0"}, {"--replay-attempt", "-1"}} {
		if _, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), args); err == nil {
			t.Error(args)
		}
	}
	cfg, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), []string{"--repeat", "3", "--skill-version", "v2", "--replay-attempt", "2", "--ids", "hp-01,ec-01", "--limit", "2", "--skip-judge", "--judge-runner", "codex", "--judge-model", "o4-mini"})
	if err != nil || cfg.Repeat != 3 || cfg.SkillVersion != "v2" || cfg.ReplayAttempt != 2 || cfg.OnlyIDs != "hp-01,ec-01" || cfg.Limit != 2 || !cfg.SkipJudge || cfg.JudgeRunner != "codex" || cfg.JudgeModel != "o4-mini" {
		t.Fatal(cfg, err)
	}
	for _, args := range [][]string{{"--only", "hp-01", "--ids", "hp-02"}, {"--limit", "-1"}} {
		if _, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), args); err == nil {
			t.Error(args)
		}
	}
	for _, args := range [][]string{
		{"--export-log", ""},
		{"--compare-base", "base-1"},
		{"--log-file", "evals/ITERATION_LOG.md"},
		{"--log-details-dir", "evals/iterations"},
		{"--history-file", "evals/history.jsonl"},
		{"--export-log", "run-1", "--only", "hp-01"},
		{"--export-log", "run-1", "--compare", "a,b"},
		{"--export-log", "run-1", "--runner", "replay"},
	} {
		if _, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), args); err == nil {
			t.Errorf("expected flag error for %v", args)
		}
	}
	expCfg, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), []string{
		"--export-log", "run-2", "--compare-base", "run-1",
		"--log-file", "evals/ITERATION_LOG.md", "--log-details-dir", "evals/iterations", "--history-file", "evals/history.jsonl",
		"--skill-version", "v1.1",
	})
	if err != nil || expCfg.ExportLog != "run-2" || expCfg.CompareBase != "run-1" || expCfg.LogDetailsDir != "evals/iterations" || expCfg.OutputPath != "" || expCfg.SkillVersion != "v1.1" {
		t.Fatalf("unexpected export-log config: %+v, err=%v", expCfg, err)
	}
}

func TestKBBaseURLFlags(t *testing.T) {
	const baseURL = "https://kb.example.org/api"
	cfg, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), []string{"--kb-base-url", baseURL})
	if err != nil || cfg.KBBaseURL != baseURL || cfg.MockKBServer {
		t.Fatalf("unexpected KB settings: %q, mock=%t, err=%v", cfg.KBBaseURL, cfg.MockKBServer, err)
	}
	for _, args := range [][]string{
		{"--kb-base-url", baseURL, "--mock-kb-server"},
		{"--kb-base-url="}, {"--kb-base-url", "  "},
		{"--kb-base-url", "kb.example.org"}, {"--kb-base-url", "ftp://kb.example.org"},
		{"--kb-base-url", "http://:8080"}, {"--kb-base-url", "http://localhost:65536"},
		{"--kb-base-url", "https://user:secret@kb.example.org"},
		{"--kb-base-url", baseURL + "?q=x"}, {"--kb-base-url", baseURL + "#foo"},
	} {
		err := run(t.Context(), flag.NewFlagSet("eval", flag.ContinueOnError), args)
		if err == nil || !strings.Contains(err.Error(), "--kb-base-url") || strings.Contains(err.Error(), "secret") {
			t.Errorf("expected KB URL validation error for %v, got %v", args, err)
		}
	}
}

func TestFlagDefaults(t *testing.T) {
	const key = "example-key-private"
	t.Setenv("OPENAI_API_KEY", key)
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	cfg, err := parseFlags(fs, nil)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	fs.SetOutput(&buf)
	fs.PrintDefaults()
	if cfg.AgySkipPermissions || cfg.OpenAIAPIKey != key || strings.Contains(buf.String(), key) {
		t.Fatal("unsafe flag defaults")
	}
}

func TestReplayEndToEndWritesResultsJSONL(t *testing.T) {
	tmpDir := t.TempDir()
	tracesDir := filepath.Join(tmpDir, "traces")
	code := 0
	fixtures := map[string]driver.Trace{
		"hp-09": {Runner: "replay", SkillLoaded: true, SkillEvidence: []string{"load_skill:ccnu-kb-cli"}, CLICalls: []driver.CLICall{{Command: "kbctl ready", ExitCode: &code}}, FinalOutput: "ready ok", RawTrace: "{}"},
		"nc-01": {Runner: "replay", CLICalls: []driver.CLICall{}, FinalOutput: "这是武汉大学的政策，不触发华师知识库。", RawTrace: "{}"},
	}
	for id, trace := range fixtures {
		if err := evalrun.WriteJSON(filepath.Join(tracesDir, id+".json"), trace); err != nil {
			t.Fatal(err)
		}
	}
	outPath := filepath.Join(tmpDir, "results.jsonl")
	args := []string{
		"--dataset", "dataset_cli_spec.jsonl", "--runner", "replay", "--workdir", "..",
		"--runs-dir", filepath.Join(tmpDir, "runs"), "--traces-dir", tracesDir, "--output", outPath,
		"--only", "hp-09,nc-01", "--concurrency", "2", "--fail-under", "100", "--skip-judge",
	}
	if err := run(t.Context(), flag.NewFlagSet("eval", flag.ContinueOnError), args); err != nil {
		t.Fatal(err)
	}
	var ids []string
	err := evalrun.ReadJournal(outPath, func(r driver.EvalResult) error {
		if !r.Passed {
			t.Errorf("case %s failed: %v", r.ID, r.FailureReasons)
		}
		ids = append(ids, r.ID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "hp-09,nc-01" {
		t.Fatalf("unexpected ordered results: %v", ids)
	}
}
