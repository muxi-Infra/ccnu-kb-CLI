// Package evalrun contains helpers for the standalone evaluation driver.
package evalrun

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

var (
	shell      = regexp.MustCompile(`(?is)^(?:"(?:[^"]*[/\\])?|'(?:[^']*[/\\])?|(?:[^\s"']*[/\\])?)(?:powershell|pwsh|cmd|bash|sh|zsh)(?:\.exe)?["']?\s+(?:(?:-[a-z]+|/d)\s+)*(?:-(?:c|lc|command)|/c)\s+(.+)$`)
	executable = regexp.MustCompile(`(?i)^(?:&\s*)?(?:"[^"]*[/\\]|'[^']*[/\\]|[^\s"']*[/\\]|["']?)kbctl(?:\.exe)?["']?(?:\s+|$)`)
)

func Unwrap(s string) string {
	s = strings.TrimSpace(s)
	for range 3 {
		m := shell.FindStringSubmatch(s)
		if m == nil {
			break
		}
		s = strings.TrimSpace(m[1])
		if joined, ok := joinQuotedArg(s); ok {
			s = joined
		} else if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[0] == s[len(s)-1] {
			if s[0] == '"' {
				inner := s[1 : len(s)-1]
				inner = strings.ReplaceAll(inner, "\\\"", "\"")
				inner = strings.ReplaceAll(inner, "`\"", "\"")
				s = inner
			} else {
				s = strings.ReplaceAll(s[1:len(s)-1], "''", "'")
			}
			s = strings.TrimSpace(s)
		}
	}
	return s
}

// Codex renders one script argument as adjacent single/double quoted
// fragments, switching quotes around $, backslashes and embedded quotes.
// Only unwrap if the fragments account for the entire argument.
func joinQuotedArg(s string) (string, bool) {
	var b strings.Builder
	for len(s) > 0 {
		q := s[0]
		if q != '"' && q != '\'' {
			return "", false
		}
		i := 1
		for ; i < len(s); i++ {
			if q == '"' {
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
					b.WriteByte(s[i])
					continue
				}
				if s[i] == '`' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '`') {
					i++
					b.WriteByte(s[i])
					continue
				}
			} else if q == '\'' {
				if s[i] == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					b.WriteByte('\'')
					continue
				}
			}
			if s[i] == q {
				break
			}
			b.WriteByte(s[i])
		}
		if i == len(s) {
			return "", false
		}
		s = s[i+1:]
	}
	return strings.TrimSpace(b.String()), true
}

// Commands returns simple shell segments in order. Only the last segment can
// use the enclosing shell's exit status. Quoted separators are data.
func Commands(command string) []string {
	parts, _ := SplitWithPipes(command)
	return parts
}

// Split returns simple shell segments and reports whether the last segment
// consumes a real pipe. Use SplitWithPipes when inspecting intermediate segments.
func Split(command string) ([]string, bool) {
	parts, piped := SplitWithPipes(command)
	if len(piped) == 0 {
		return parts, false
	}
	return parts, piped[len(piped)-1]
}

// SplitWithPipes splits an unwrapped shell command into segments and returns a
// parallel boolean slice where piped[i] is true iff parts[i] immediately follows
// a real pipe operator '|'. A quoted '|' or logical '||' is never treated as a pipe.
func SplitWithPipes(command string) ([]string, []bool) {
	s := Unwrap(command)
	var result []string
	var pipedFlags []bool
	piped := false
	add := func(part string) bool {
		part = strings.TrimSpace(part)
		if part == "" {
			return false
		}
		if loc := executable.FindStringIndex(part); loc != nil {
			part = strings.TrimSpace("kbctl " + part[loc[1]:])
		}
		result = append(result, part)
		pipedFlags = append(pipedFlags, piped)
		return true
	}
	start := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' {
				if c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
					continue
				}
				if c == '`' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '`') {
					i++
					continue
				}
			} else if quote == '\'' {
				if c == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case ';', '|', '\n', '&':
			if c == '&' && strings.TrimSpace(s[start:i]) == "" {
				continue
			}
			added := add(s[start:i])
			if c == '|' {
				if i+1 < len(s) && s[i+1] == '|' {
					piped = false
					i++
				} else {
					piped = true
				}
			} else if c == '\n' && !added && piped {
				// Preserve pipe state across a line continuation right after '|'.
			} else {
				piped = false
				if i+1 < len(s) && c == '&' && s[i+1] == '&' {
					i++
				}
			}
			start = i + 1
		}
	}
	add(s[start:])
	return result, pipedFlags
}

func IsKB(s string) bool { return s == "kbctl" || strings.HasPrefix(s, "kbctl ") }

// IsHelp classifies a normalized kbctl invocation without executing it.
func IsHelp(s string) bool {
	args, err := Args(s)
	if err != nil {
		return false
	}
	if args[0] == "help" {
		return true
	}
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "-h", "--help", "--help=true", "-h=true":
			return true
		}
	}
	return false
}

// Args accepts one kbctl invocation. It never expands variables, invokes a
// shell, or uses a model-provided executable path.
func Args(command string) ([]string, error) {
	var args []string
	var word strings.Builder
	var quote rune
	active := false
	flush := func() {
		if active {
			args = append(args, word.String())
			word.Reset()
			active = false
		}
	}
	for _, r := range command {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
			continue
		}
		switch {
		case strings.ContainsRune("|;&<>$\x60\r\n\x00", r):
			return nil, errors.New("shell operators are disabled")
		case unicode.IsSpace(r):
			flush()
		case r == '\'' || r == '"':
			quote = r
			active = true
		default:
			word.WriteRune(r)
			active = true
		}
	}
	flush()
	if quote != 0 || len(args) < 2 {
		return nil, errors.New("expected a single kbctl command with balanced quotes")
	}
	switch strings.ToLower(strings.ReplaceAll(args[0], "\\", "/")) {
	case "kbctl", "kbctl.exe", "./kbctl", "./kbctl.exe":
		return args[1:], nil
	}
	return nil, errors.New("only kbctl is allowed")
}
