package driver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

// PowerShell Select-String and numbered source listings prepend a location.
var sourcePrefix = regexp.MustCompile(`^(?:(?:[^:\r\n]+\.(?:go|md)):\d+:| *\d+  |[ >] )`)

// Codex has already decoded the console stream as UTF-8. Replacement
// characters cannot be reversed. Reproduce that loss on known source lines
// and restore only unique matches in file reads. Never rewrite RawTrace,
// shell commands, JSON responses, or the agent's answer.
func restorePowerShellOutput(tr *Trace, cfg Config) {
	for i := range tr.CLICalls {
		call := &tr.CLICalls[i]
		if !strings.ContainsRune(call.Stdout, utf8.RuneError) {
			continue
		}
		cmd := strings.ToLower(strings.ReplaceAll(call.Command, "\\", "/"))
		if !strings.Contains(cmd, "get-content") && !strings.Contains(cmd, "select-string") {
			continue
		}

		sources := map[string]string{}
		if strings.Contains(cmd, "readme.md") {
			addSourceLines(sources, filepath.Join(cfg.WorkDir, "README.md"))
		}
		if strings.Contains(cmd, "skill.md") && pathMatchesSkill(call.Command, cfg.SkillName, cfg.SkillPath) {
			addSourceLines(sources, cfg.skillFile())
		}
		if strings.Contains(cmd, ".go") {
			// Use only known repository paths, never open a path from a trace.
			for _, pattern := range []string{"main.go", "cmd/*.go", "internal/*/*.go"} {
				paths, _ := filepath.Glob(filepath.Join(cfg.WorkDir, pattern))
				for _, path := range paths {
					if strings.Contains(cmd, strings.ToLower(filepath.Base(path))) {
						addSourceLines(sources, path)
					}
				}
			}
		}
		if len(sources) == 0 {
			continue
		}
		lines := strings.Split(call.Stdout, "\n")
		for j, line := range lines {
			key := strings.TrimSuffix(line, "\r")
			prefix := ""
			if _, found := sources[key]; !found {
				prefix = sourcePrefix.FindString(key)
			}
			if original := sources[key[len(prefix):]]; original != "" {
				lines[j] = prefix + original + line[len(key):]
				call.RestoredLines++
			}
		}
		call.Stdout = strings.Join(lines, "\n")
	}
}

func addSourceLines(sources map[string]string, path string) {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(data) {
		return
	}
	gbk := simplifiedchinese.GBK.NewEncoder()
	decoder := unicode.UTF8.NewDecoder()
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if len(line) == utf8.RuneCountInString(line) || strings.ContainsRune(line, utf8.RuneError) {
			continue
		}
		legacy, err := gbk.String(line)
		if err != nil {
			continue
		}
		damaged, err := decoder.String(legacy)
		if err != nil || !strings.ContainsRune(damaged, utf8.RuneError) {
			continue
		}
		if previous, ok := sources[damaged]; ok && previous != line {
			sources[damaged] = "" // ambiguous, including any subsequent matches
		} else {
			sources[damaged] = line
		}
	}
}
