package driver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

func loadDataset(path string) ([]TestCase, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var cases []TestCase
	seen := map[string]bool{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var tc TestCase
		if err := json.Unmarshal([]byte(line), &tc); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		id := strings.ToLower(tc.ID)
		if !evalrun.ValidID(tc.ID) || seen[id] {
			return nil, fmt.Errorf("line %d: invalid or duplicate id %q", lineNo, tc.ID)
		}
		seen[id] = true
		if tc.ExpectedCLIPattern != nil {
			if _, err := regexp.Compile(*tc.ExpectedCLIPattern); err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNo, err)
			}
		}
		cases = append(cases, tc)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return cases, nil
}

func filterCases(cases []TestCase, onlyCSV string) ([]TestCase, error) {
	onlyCSV = strings.TrimSpace(onlyCSV)
	if onlyCSV == "" {
		return cases, nil
	}
	wanted := make(map[string]bool)
	for _, id := range strings.Split(onlyCSV, ",") {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			wanted[trimmed] = true
		}
	}
	var out []TestCase
	for _, tc := range cases {
		if wanted[tc.ID] {
			out = append(out, tc)
			delete(wanted, tc.ID)
		}
	}
	if len(wanted) > 0 {
		return nil, fmt.Errorf("unknown case IDs in --only: %v", wanted)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no test cases matched --only=%q", onlyCSV)
	}
	return out, nil
}
