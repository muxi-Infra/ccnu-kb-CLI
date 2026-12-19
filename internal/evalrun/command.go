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
				s = strings.ReplaceAll(s[1:len(s)-1], "\\\"", "\"")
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
		for ; i < len(s) && s[i] != q; i++ {
			if q == '"' && s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
			}
			b.WriteByte(s[i])
		}
		if i == len(s) || i+1 < len(s) && s[i+1] == q {
			return "", false
		}
		s = s[i+1:]
	}
	return strings.TrimSpace(b.String()), true
}

// Commands returns simple shell segments in order. Only the last segment can
// use the enclosing shell's exit status. Quoted separators are data.
func Commands(command string) []string {
	parts, _ := Split(command)
	return parts
}

// Split also reports whether the last segment consumes a real pipe. A quoted
// "|" or the shell's || operator cannot serve as stdin evidence.
func Split(command string) ([]string, bool) {
	s := Unwrap(command)
	var result []string
	var piped, lastPiped bool
	add := func(part string) {
		part = strings.TrimSpace(part)
		if part == "" {
			return
		}
		if loc := executable.FindStringIndex(part); loc != nil {
			part = strings.TrimSpace("kbctl " + part[loc[1]:])
		}
		result = append(result, part)
		lastPiped = piped
	}
	start := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) && s[i+1] == '"' {
				i++
				continue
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
			add(s[start:i])
			piped = c == '|'
			if i+1 < len(s) && (c == '&' || c == '|') && s[i+1] == c {
				piped = false
				i++
			}
			start = i + 1
		}
	}
	add(s[start:])
	return result, lastPiped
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
