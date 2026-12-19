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
	cfg, err := parseFlags(flag.NewFlagSet("eval", flag.ContinueOnError), []string{"--repeat", "3", "--skill-version", "v2", "--replay-attempt", "2"})
	if err != nil || cfg.Repeat != 3 || cfg.SkillVersion != "v2" || cfg.ReplayAttempt != 2 {
		t.Fatal(cfg, err)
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
		"--dataset", "dataset.jsonl", "--runner", "replay", "--workdir", "..",
		"--runs-dir", filepath.Join(tmpDir, "runs"), "--traces-dir", tracesDir, "--output", outPath,
		"--only", "hp-09,nc-01", "--concurrency", "2", "--fail-under", "100",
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
