package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

func systemPrompt(cfg Config, skillDesc string) string {
	return fmt.Sprintf(`You are an AI assistant working in the repository %s.
You have access to two tools:
1. load_skill: Load a skill's instructions when the user's request falls within that skill's scope.
2. run_command: Run one kbctl command directly. Pass stdin separately. Shell scripts and pipelines are disabled.

Available skills:
- %s: %s

Rules:
- Only call load_skill("%s") when the user's request actually matches this skill's scope.
- Do NOT load the skill for unrelated tasks (other universities, personal/real-time info like grades/weather/canteen, write/delete/ingestion tasks, or normal Go repo development).
- When the skill is loaded, follow its instructions strictly. If required parameters are missing or ambiguous in a way that would produce an invalid command, ask the user for clarification instead of running an invalid command.`,
		cfg.WorkDir, cfg.SkillName, skillDesc, cfg.SkillName)
}

func openAITools() []any {
	return []any{
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "load_skill",
				"description": "Load the full instructions for an available skill by name.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{
							"type":        "string",
							"description": "The exact skill name to load.",
						},
					},
					"required": []string{"name"},
				},
			},
		},
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "run_command",
				"description": "Run one kbctl command, without a shell, and return exit_code, stdout, and stderr.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{
							"type":        "string",
							"description": "One kbctl command with quoted arguments.",
						},
						"stdin": map[string]any{"type": "string", "description": "Optional input for --stdin"},
					},
					"required": []string{"command"},
				},
			},
		},
	}
}

func (s *openAISession) executeTool(ctx context.Context, call chatToolCall) (string, error) {
	switch call.Function.Name {
	case "load_skill":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || strings.TrimSpace(args.Name) == "" {
			return "", errors.New("invalid load_skill arguments")
		}
		var toolOut string
		if strings.EqualFold(strings.TrimSpace(args.Name), s.cfg.SkillName) {
			s.trace.SkillLoaded = true
			s.trace.SkillEvidence = appendUnique(s.trace.SkillEvidence, "load_skill:"+args.Name)
			toolOut = s.skillBody
		} else {
			toolOut = fmt.Sprintf("skill %q not found", args.Name)
		}
		s.events = append(s.events, map[string]any{
			"tool": "load_skill",
			"args": args,
		})
		return toolOut, nil
	case "run_command":
		var args struct {
			Command string `json:"command"`
			Stdin   string `json:"stdin"`
		}
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || strings.TrimSpace(args.Command) == "" {
			return "", errors.New("invalid run_command arguments")
		}
		cliCall := execLocalCommand(ctx, args.Command, args.Stdin, s.cfg.kbEndpoint())
		s.trace.CLICalls = append(s.trace.CLICalls, cliCall)
		resultJSON, _ := json.Marshal(cliCall)
		s.events = append(s.events, map[string]any{
			"tool":   "run_command",
			"result": cliCall,
		})
		return string(resultJSON), nil
	default:
		return fmt.Sprintf("unknown tool %q", call.Function.Name), nil
	}
}

func execLocalCommand(ctx context.Context, command, stdin string, endpoint evalrun.KBEndpoint) CLICall {
	var stdout, stderr bytes.Buffer
	args, err := evalrun.Args(command)
	code := 1
	if err != nil {
		stderr.WriteString(err.Error())
	} else {
		code = evalrun.RunKB(ctx, args, strings.NewReader(stdin), &stdout, &stderr, endpoint)
	}
	return CLICall{Command: command, Stdin: stdin, ExitCode: &code, Stdout: stdout.String(), Stderr: stderr.String()}
}

func extractSkillDescription(skillBody string) string {
	// Extract description from YAML frontmatter if present.
	lines := strings.Split(skillBody, "\n")
	inFM := false
	inDesc := false
	var descLines []string
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "---" {
			if !inFM {
				inFM = true
				continue
			}
			break
		}
		if !inFM {
			continue
		}
		if strings.HasPrefix(line, "description:") {
			inDesc = true
			rest := strings.TrimSpace(strings.TrimPrefix(line, "description:"))
			if rest != "" && rest != ">" && rest != ">-" && rest != "|" && rest != "|-" {
				descLines = append(descLines, rest)
			}
			continue
		}
		if inDesc {
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				descLines = append(descLines, strings.TrimSpace(line))
			} else {
				inDesc = false
			}
		}
	}
	if len(descLines) > 0 {
		return strings.Join(descLines, " ")
	}
	return "Query CCNU knowledge base policies, notices, regulations, and campus documents via kbctl CLI."
}
