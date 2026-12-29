package driver

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ccnu-kb-cli/internal/evalrun"
)

// Config holds runtime options for an evaluation batch.
type Config struct {
	RunsDir             string
	RunID               string
	Resume              bool
	Repeat              int
	Append              int
	RetryFailed         bool
	Compare             string
	ExportLog           string
	CompareBase         string
	LogFile             string
	LogDetailsDir       string
	HistoryFile         string
	SkillVersion        string
	ReplayRound         int
	ReplayAttempt       int
	replayIndex         map[string]EvalResult
	mockURL             string
	DatasetPath         string
	OutputPath          string
	TracesDir           string
	Runner              string
	RunnerCmd           string
	Model               string
	SkillName           string
	SkillPath           string
	WorkDir             string
	Timeout             time.Duration
	Concurrency         int
	OnlyIDs             string
	Limit               int
	MockKBServer        bool
	KBBaseURL           string
	AgySkipPermissions  bool
	CodexSandbox        string
	OpenAIBaseURL       string
	OpenAIAPIKey        string
	MaxTurns            int
	FailUnder           float64
	SkipJudge           bool
	JudgeRunner         string
	JudgeModel          string
	JudgePromptPath     string
	JudgeBaseURL        string
	JudgeAPIKey         string
	JudgeTimeout        time.Duration
	judgePromptTemplate string
	judgePromptDigest   string
	judgeEnvInfo        JudgeEnvResolution
}

func (cfg Config) kbEndpoint() evalrun.KBEndpoint {
	if cfg.mockURL != "" {
		return evalrun.KBEndpoint{BaseURL: cfg.mockURL, Mock: true}
	}
	return evalrun.KBEndpoint{BaseURL: cfg.KBBaseURL}
}

func (cfg *Config) prepare() ([]TestCase, error) {
	if cfg.KBBaseURL != "" {
		if cfg.MockKBServer {
			return nil, errors.New("--kb-base-url and --mock-kb-server are mutually exclusive")
		}
		cfg.KBBaseURL = strings.TrimSpace(cfg.KBBaseURL)
		if err := cfg.kbEndpoint().Validate(); err != nil {
			return nil, fmt.Errorf("--kb-base-url: %w", err)
		}
		cfg.KBBaseURL = strings.TrimRight(cfg.KBBaseURL, "/")
	}
	if cfg.Repeat < 0 || cfg.Append < 0 || cfg.ReplayRound < 0 || cfg.ReplayAttempt < 0 || cfg.Limit < 0 || math.IsNaN(cfg.FailUnder) || cfg.FailUnder < 0 || cfg.FailUnder > 100 {
		return nil, errors.New("invalid round, attempt, --limit or --fail-under value")
	}
	if (cfg.Resume && cfg.RetryFailed) || (cfg.Append > 0 && (cfg.Resume || cfg.RetryFailed)) || (cfg.existing() && cfg.Repeat > 1) {
		return nil, errors.New("choose only one of --repeat, --resume, --append and --retry-failed")
	}
	if cfg.existing() && cfg.RunID == "" {
		return nil, errors.New("continuing a batch requires --run-id")
	}
	if cfg.Repeat == 0 {
		cfg.Repeat = 1
	}
	if cfg.ReplayRound == 0 {
		cfg.ReplayRound = 1
	}
	var err error
	cfg.WorkDir, err = filepath.Abs(cfg.WorkDir)
	if err != nil {
		return nil, err
	}
	cases, err := loadDataset(cfg.DatasetPath)
	if err != nil {
		return nil, fmt.Errorf("load dataset %s: %w", cfg.DatasetPath, err)
	}
	cases, err = filterCases(cases, cfg.OnlyIDs, cfg.Limit)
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
	cfg.Concurrency = max(cfg.Concurrency, 1)
	if cfg.Runner == "openai" && cfg.Model == "" {
		cfg.Model = envOrDefault("OPENAI_MODEL", "gpt-4o-mini")
	}
	if cfg.Runner == "replay" && cfg.TracesDir == "" {
		cfg.TracesDir = filepath.Join("evals", "traces")
	}
	if cfg.RunsDir == "" {
		cfg.RunsDir = filepath.Join(filepath.Dir(cfg.DatasetPath), "runs")
	}

	anyUseJudge := false
	for _, tc := range cases {
		if tc.UseJudge {
			anyUseJudge = true
			break
		}
	}
	if !cfg.SkipJudge && anyUseJudge {
		info, err := ResolveJudgeConfig(cfg)
		if err != nil {
			return nil, err
		}
		cfg.judgeEnvInfo = info
		rawPrompt, err := os.ReadFile(cfg.JudgePromptPath)
		if err != nil {
			return nil, fmt.Errorf("read judge prompt %s: %w", cfg.JudgePromptPath, err)
		}
		cfg.judgePromptTemplate = string(rawPrompt)
		cfg.judgePromptDigest = evalrun.Digest(rawPrompt)
	} else {
		// Judge will not execute (--skip-judge or all selected cases have use_judge=false).
		// Clear judge fields so config.json, summary.json, and settings_sha256 remain clean.
		cfg.JudgeRunner = ""
		cfg.JudgeModel = ""
		cfg.JudgeBaseURL = ""
		cfg.JudgeAPIKey = ""
		cfg.JudgeTimeout = 0
		cfg.judgePromptTemplate = ""
		cfg.judgePromptDigest = ""
	}
	return cases, nil
}

func (cfg Config) existing() bool { return cfg.Resume || cfg.RetryFailed || cfg.Append > 0 }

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
