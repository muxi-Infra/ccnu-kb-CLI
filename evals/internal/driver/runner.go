package driver

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

func resolveRunner(cfg Config) (string, error) {
	r := strings.ToLower(strings.TrimSpace(cfg.Runner))
	switch r {
	case "agy", "codex", "claude", "openai", "custom", "replay":
		if r == "custom" && strings.TrimSpace(cfg.RunnerCmd) == "" {
			return "", errors.New("--runner custom requires --runner-cmd")
		}
		if r == "openai" && strings.TrimSpace(cfg.OpenAIAPIKey) == "" {
			return "", errors.New("--runner openai requires OPENAI_API_KEY or --openai-api-key")
		}
		return r, nil
	case "", "auto":
		if strings.TrimSpace(cfg.OpenAIAPIKey) != "" {
			return "openai", nil
		}
		for _, candidate := range []string{"agy", "codex", "claude"} {
			if _, err := exec.LookPath(candidate); err == nil {
				return candidate, nil
			}
		}
		return "", errors.New("auto runner detection failed: set OPENAI_API_KEY, install agy/codex/claude on PATH, or pass --runner custom / --runner replay")
	default:
		return "", fmt.Errorf("unsupported --runner %q (expected auto|agy|codex|claude|openai|custom|replay)", cfg.Runner)
	}
}

func executionError(runner string, err error) Trace {
	return Trace{Runner: runner, RunnerExitCode: -1, RunnerError: err.Error()}
}

var secretPattern = regexp.MustCompile(`(?i)(bearer\s+|(?:api[_-]?key|password|access[_-]?token|authorization)["']?\s*[:=]\s*["']?(?:bearer\s+)?)([^\s"',}]+)`)

func redactTrace(t *Trace, key string) {
	clean := func(s string) string {
		if key != "" {
			s = strings.ReplaceAll(s, key, "[REDACTED]")
		}
		return secretPattern.ReplaceAllString(s, "${1}[REDACTED]")
	}
	t.RawTrace = clean(t.RawTrace)
	t.RunnerError = clean(t.RunnerError)
	t.FinalOutput = clean(t.FinalOutput)
	for i, s := range t.SkillEvidence {
		t.SkillEvidence[i] = clean(s)
	}
	for i := range t.CLICalls {
		c := &t.CLICalls[i]
		c.Command = clean(c.Command)
		c.Stdin = clean(c.Stdin)
		c.Stdout = clean(c.Stdout)
		c.Stderr = clean(c.Stderr)
	}
}

func executeCase(parent context.Context, cfg Config, tc TestCase) (tr Trace) {
	ctx, cancel := context.WithTimeout(parent, cfg.Timeout)
	defer cancel()
	defer func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			tr.RunnerExitCode = -1
			tr.RunnerError = "timeout after " + cfg.Timeout.String()
		}
		if tr.Runner == "codex" {
			restorePowerShellOutput(&tr, cfg)
		}
		redactTrace(&tr, cfg.OpenAIAPIKey)
	}()
	switch cfg.Runner {
	case "replay":
		tr = runReplay(cfg, tc)
		// Archived agy traces predating agy stream-json parser support have raw_trace
		// populated while normalized fields are empty.
		if tr.Runner == "agy" && !tr.SkillLoaded && len(tr.CLICalls) == 0 && strings.TrimSpace(tr.FinalOutput) == "" && strings.TrimSpace(tr.RawTrace) != "" {
			reparsed := ParseTrace(tr.Runner, tr.RawTrace, "", cfg.SkillName, cfg.SkillPath)
			reparsed.RunnerExitCode = tr.RunnerExitCode
			if tr.RunnerError != "" {
				reparsed.ParseError = tr.ParseError
				reparsed.RunnerError = tr.RunnerError
			}
			tr = reparsed
		}
		// Archived traces may predate support for this shell's quoting.
		if !tr.SkillLoaded {
			tr.detectSkillReads(cfg.SkillName, cfg.SkillPath)
		}
		return tr
	case "openai":
		return runOpenAI(ctx, cfg, tc)
	default:
		return runSubprocess(ctx, cfg, tc)
	}
}
