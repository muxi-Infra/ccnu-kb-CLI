package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config holds runtime options for an evaluation batch.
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

func (cfg *Config) prepare() ([]TestCase, error) {
	var err error
	cfg.WorkDir, err = filepath.Abs(cfg.WorkDir)
	if err != nil {
		return nil, err
	}
	cases, err := loadDataset(cfg.DatasetPath)
	if err != nil {
		return nil, fmt.Errorf("load dataset %s: %w", cfg.DatasetPath, err)
	}
	cases, err = filterCases(cases, cfg.OnlyIDs)
	if err != nil {
		return nil, err
	}
	if len(cases) == 0 {
		return nil, errors.New("no test cases selected")
	}
	cfg.Runner, err = resolveRunner(*cfg)
	if err != nil {
		return nil, err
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
	return cases, nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func (cfg Config) skillFile() string {
	if filepath.IsAbs(cfg.SkillPath) {
		return cfg.SkillPath
	}
	return filepath.Join(cfg.WorkDir, cfg.SkillPath)
}
