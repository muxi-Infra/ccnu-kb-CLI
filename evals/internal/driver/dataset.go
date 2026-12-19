package driver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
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
		tc, err := decodeCase(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		id := strings.ToLower(tc.ID)
		if !evalrun.ValidID(tc.ID) || seen[id] {
			return nil, fmt.Errorf("line %d: invalid or duplicate id %q", lineNo, tc.ID)
		}
		seen[id] = true
		cases = append(cases, tc)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return cases, nil
}

// Keep explicit false/null distinct from absent fields. A typo must never
// silently convert a positive case to a negative or clarification case.
func decodeCase(line string) (TestCase, error) {
	var tc TestCase
	var row struct {
		ID            string          `json:"id"`
		Category      string          `json:"category"`
		Input         string          `json:"input"`
		ShouldTrigger *bool           `json:"should_trigger"`
		Pattern       json.RawMessage `json:"expected_cli_pattern"`
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&row); err != nil {
		return tc, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return tc, fmt.Errorf("expected one JSON object per line")
	}
	if strings.TrimSpace(row.Input) == "" {
		return tc, fmt.Errorf("missing or blank input")
	}
	if row.ShouldTrigger == nil {
		return tc, fmt.Errorf("missing or null should_trigger")
	}
	if row.Pattern == nil {
		return tc, fmt.Errorf("missing expected_cli_pattern (use explicit null if appropriate)")
	}
	tc = TestCase{ID: row.ID, Category: row.Category, Input: row.Input, ShouldTrigger: *row.ShouldTrigger}
	if err := json.Unmarshal(row.Pattern, &tc.ExpectedCLIPattern); err != nil {
		return tc, fmt.Errorf("expected_cli_pattern: %w", err)
	}
	if p := tc.ExpectedCLIPattern; p != nil {
		if strings.TrimSpace(*p) == "" {
			return tc, fmt.Errorf("empty expected_cli_pattern")
		}
		if _, err := regexp.Compile(*p); err != nil {
			return tc, fmt.Errorf("expected_cli_pattern: %w", err)
		}
	}
	switch tc.Category {
	case "happy_path":
		if !tc.ShouldTrigger || tc.ExpectedCLIPattern == nil {
			return tc, fmt.Errorf("happy_path requires should_trigger=true and a CLI pattern")
		}
	case "negative_case":
		if tc.ShouldTrigger || tc.ExpectedCLIPattern != nil {
			return tc, fmt.Errorf("negative_case requires should_trigger=false and a null pattern")
		}
	case "edge_case":
		if !tc.ShouldTrigger {
			return tc, fmt.Errorf("edge_case requires should_trigger=true")
		}
	default:
		return tc, fmt.Errorf("unknown category %q", tc.Category)
	}
	return tc, nil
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
