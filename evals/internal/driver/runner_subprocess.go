package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ccnu-kb-cli/internal/evalrun"
)

// subprocessCommand only builds arguments. All backends use the same
// workspace, environment, output collection and exit-code handling.
func subprocessCommand(cfg Config, tc TestCase) (string, []string, error) {
	var args []string
	switch cfg.Runner {
	case "agy":
		args = []string{"-p", tc.Input, "--output-format", "stream-json"}
		if cfg.AgySkipPermissions {
			args = append(args, "--dangerously-skip-permissions")
		} else {
			args = append(args, "--mode", "auto")
		}
	case "claude":
		args = []string{"-p", tc.Input, "--output-format", "stream-json", "--verbose"}
	case "codex":
		args = []string{"exec", "--json", "--ephemeral", "--skip-git-repo-check", "-C", cfg.WorkDir}
		if cfg.CodexSandbox != "" {
			args = append(args, "-s", cfg.CodexSandbox)
		}
		if cfg.Model != "" {
			args = append(args, "-m", cfg.Model)
		}
		return cfg.Runner, append(args, tc.Input), nil
	case "custom":
		rendered := strings.ReplaceAll(cfg.RunnerCmd, "{prompt}", shellQuote(tc.Input))
		if runtime.GOOS == "windows" {
			bin := "pwsh"
			if _, err := exec.LookPath(bin); err != nil {
				bin = "powershell"
			}
			return bin, []string{"-NoProfile", "-Command", rendered}, nil
		}
		return "sh", []string{"-c", rendered}, nil
	default:
		return "", nil, fmt.Errorf("unsupported runner %s", cfg.Runner)
	}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	return cfg.Runner, args, nil
}

func runSubprocess(ctx context.Context, cfg Config, tc TestCase) Trace {
	dir, err := os.MkdirTemp("", "kb-eval-*")
	if err != nil {
		return executionError(cfg.Runner, err)
	}
	defer os.RemoveAll(dir)
	endpoint := cfg.kbEndpoint()
	if err := evalrun.Populate(cfg.WorkDir, dir, cfg.SkillPath, endpoint); err != nil {
		return executionError(cfg.Runner, err)
	}
	if cfg.Runner == "codex" || cfg.Runner == "agy" {
		if err := stageAgentSkill(cfg, dir); err != nil {
			return executionError(cfg.Runner, err)
		}
	}
	if cfg.Runner == "codex" && runtime.GOOS == "windows" {
		// Constrained Language Mode can block Console.OutputEncoding.
		// Native type writes the original file bytes to redirected stdout.
		const note = "For UTF-8 text files on Windows, use cmd.exe /d /c type <path> as a standalone command without a PowerShell pipeline. Get-Content may emit legacy code-page bytes in this shell.\n"
		if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(note), 0600); err != nil {
			return executionError(cfg.Runner, err)
		}
	}
	cfg.WorkDir = dir
	bin, args, err := subprocessCommand(cfg, tc)
	if err != nil {
		return executionError(cfg.Runner, err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = dir
	cmd.Env = evalrun.Environment(dir, endpoint.BaseURL)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()
	exitCode := 0
	runnerErr := ""
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			exitCode = -1
			runnerErr = fmt.Sprintf("timeout after running %s", cfg.Runner)
		} else {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
				runnerErr = err.Error()
			} else {
				exitCode = -1
				runnerErr = err.Error()
			}
		}
	}

	trace := ParseTrace(cfg.Runner, stdout.String(), stderr.String(), cfg.SkillName, cfg.SkillPath)
	trace.RunnerExitCode = exitCode
	if runnerErr != "" {
		trace.ParseError = false
		trace.RunnerError = runnerErr
	}
	return trace
}

// Install only the selected skill for native discovery, without importing
// the developer's other .agents files or requiring the model to use it.
func stageAgentSkill(cfg Config, dir string) error {
	if !evalrun.ValidID(cfg.SkillName) {
		return fmt.Errorf("invalid skill name %q", cfg.SkillName)
	}
	path := cfg.skillFile()
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("expected a regular skill file: %s", path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, ".agents", "skills", cfg.SkillName)
	if err := os.MkdirAll(dst, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "SKILL.md"), body, 0600)
}

func shellQuote(s string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}
