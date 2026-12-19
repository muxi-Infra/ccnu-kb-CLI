package driver

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

var (
	exitCodePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)command exited with code\s+(-?\d+)`),
		regexp.MustCompile(`(?i)exit[_\s-]*code\s*[:=]\s*(-?\d+)`),
		regexp.MustCompile(`(?i)exit status\s+(-?\d+)`),
	}
)

func isSkillToolName(name string) bool {
	switch name {
	case "skill", "load_skill", "use_skill", "activate_skill", "get_skill":
		return true
	default:
		return false
	}
}

func isFileReadToolName(name string) bool {
	switch name {
	case "read", "read_file", "view_file", "open_file", "cat_file", "get_file":
		return true
	default:
		return false
	}
}

func isShellToolName(name string) bool {
	switch name {
	case "bash", "sh", "shell", "run_command", "exec_command", "execute_command", "terminal", "run_shell_command":
		return true
	default:
		return false
	}
}

func pathMatchesSkill(path, skillName, skillPath string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	norm := strings.ReplaceAll(strings.ToLower(strings.ReplaceAll(path, "\\", "/")), "//", "/")
	normTarget := strings.ToLower(strings.ReplaceAll(skillPath, "\\", "/"))
	normSkill := strings.ToLower(skillName)

	if normTarget != "" && strings.HasSuffix(norm, normTarget) {
		return true
	}
	return normSkill != "" && strings.Contains(norm, normSkill+"/skill.md")
}

var skillReader = regexp.MustCompile(`(?i)^(?:cat|type|get-content|gc|more|head|tail|sed|less|bat|read-file)\s+|\.read_(?:text|bytes)\(|\bopen\(`)

func commandReadsSkill(cmd, skillName, skillPath string) bool {
	for _, part := range evalrun.Commands(cmd) {
		if skillReader.MatchString(part) && pathMatchesSkill(part, skillName, skillPath) {
			return true
		}
	}
	return false
}

func matchesSkillRef(m map[string]any, skillName, skillPath string) bool {
	for _, key := range []string{"name", "skill", "skill_name", "path", "file_path", "Path"} {
		val := getString(m, key)
		if strings.EqualFold(strings.TrimSpace(val), skillName) || pathMatchesSkill(val, skillName, skillPath) {
			return true
		}
	}
	return false
}

func extractInputMap(obj map[string]any) map[string]any {
	for _, key := range []string{"input", "arguments", "args", "parameters"} {
		switch v := obj[key].(type) {
		case map[string]any:
			return v
		case string:
			var parsed map[string]any
			if err := json.Unmarshal([]byte(v), &parsed); err == nil {
				return parsed
			}
		}
	}
	return obj
}

func extractToolResultContent(obj map[string]any) string {
	for _, key := range []string{"content", "output", "result", "stdout"} {
		if v, ok := obj[key]; ok {
			s := anyToString(v)
			if s != "" {
				return s
			}
		}
	}
	return ""
}

func parseExitCodeFromText(text string) (int, bool) {
	for _, rx := range exitCodePatterns {
		if m := rx.FindStringSubmatch(text); len(m) == 2 {
			if code, err := strconv.Atoi(m[1]); err == nil {
				return code, true
			}
		}
	}
	return 0, false
}

func getString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func getInt(m map[string]any, key string) (int, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t := getString(m, "text"); t != "" {
					parts = append(parts, t)
					continue
				}
			}
			if s := anyToString(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func appendUnique(slice []string, item string) []string {
	for _, existing := range slice {
		if existing == item {
			return slice
		}
	}
	return append(slice, item)
}
