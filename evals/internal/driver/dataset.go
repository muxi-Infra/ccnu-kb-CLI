package driver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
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
		ID              string          `json:"id"`
		Category        string          `json:"category"`
		Input           string          `json:"input"`
		ShouldTrigger   *bool           `json:"should_trigger"`
		ExpectedCLI     json.RawMessage `json:"expected_cli"`
		UseJudge        *bool           `json:"use_judge"`
		GradingCriteria json.RawMessage `json:"grading_criteria"`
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
	if row.ExpectedCLI == nil {
		return tc, fmt.Errorf("missing expected_cli (use explicit null if appropriate)")
	}
	if row.UseJudge == nil {
		return tc, fmt.Errorf("missing or null use_judge")
	}
	if row.GradingCriteria == nil {
		return tc, fmt.Errorf("missing grading_criteria (use explicit null when use_judge is false)")
	}

	tc = TestCase{
		ID:            row.ID,
		Category:      row.Category,
		Input:         row.Input,
		ShouldTrigger: *row.ShouldTrigger,
		UseJudge:      *row.UseJudge,
	}

	if err := decodeExpectedCLI(row.ExpectedCLI, &tc.ExpectedCLI); err != nil {
		return tc, fmt.Errorf("expected_cli: %w", err)
	}
	if err := json.Unmarshal(row.GradingCriteria, &tc.GradingCriteria); err != nil {
		return tc, fmt.Errorf("grading_criteria: %w", err)
	}
	if tc.UseJudge {
		if tc.GradingCriteria == nil || strings.TrimSpace(*tc.GradingCriteria) == "" {
			return tc, fmt.Errorf("use_judge=true requires non-empty grading_criteria")
		}
	} else if tc.GradingCriteria != nil && strings.TrimSpace(*tc.GradingCriteria) != "" {
		return tc, fmt.Errorf("use_judge=false should have null grading_criteria")
	}

	switch tc.Category {
	case "happy_path":
		if !tc.ShouldTrigger || tc.ExpectedCLI == nil {
			return tc, fmt.Errorf("happy_path requires should_trigger=true and a structured expected_cli")
		}
		if !tc.UseJudge {
			return tc, fmt.Errorf("happy_path requires use_judge=true")
		}
	case "negative_case":
		if tc.ShouldTrigger || tc.ExpectedCLI != nil {
			return tc, fmt.Errorf("negative_case requires should_trigger=false and null expected_cli")
		}
		if tc.UseJudge {
			return tc, fmt.Errorf("negative_case requires use_judge=false")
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

func decodeExpectedCLI(raw json.RawMessage, out **ExpectedCLI) error {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		*out = nil
		return nil
	}
	var spec ExpectedCLI
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("unexpected trailing data")
	}
	if err := validateExpectedCLI(&spec); err != nil {
		return err
	}
	*out = &spec
	return nil
}

func validateExpectedCLI(spec *ExpectedCLI) error {
	switch spec.Subcommand {
	case "search", "record", "info", "health", "ready":
	default:
		return fmt.Errorf("invalid subcommand %q", spec.Subcommand)
	}
	for _, m := range spec.InputModesAnyOf {
		if m != "input-json" && m != "stdin" {
			return fmt.Errorf("invalid input_modes_any_of entry %q", m)
		}
	}
	for k, v := range spec.Flags {
		name := canonicalFlagName(k)
		if name == "" {
			return fmt.Errorf("blank flag name")
		}
		if err := validateExpectedFlagValue(name, v); err != nil {
			return err
		}
	}
	if spec.JSONBody != nil {
		if spec.JSONBody.PageSizeRange != nil {
			if err := validateIntRange(spec.JSONBody.PageSizeRange); err != nil {
				return fmt.Errorf("json_body.page_size_range: %w", err)
			}
		}
	}
	seenCodes := make(map[int]bool, len(spec.AllowExitCodes))
	for _, code := range spec.AllowExitCodes {
		if code < 0 || code > 5 {
			return fmt.Errorf("allow_exit_codes entry %d out of valid kbctl range [0..5]", code)
		}
		if seenCodes[code] {
			return fmt.Errorf("duplicate allow_exit_codes entry %d", code)
		}
		seenCodes[code] = true
	}
	return nil
}

func validateExpectedFlagValue(name string, v any) error {
	switch val := v.(type) {
	case string:
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("flag %q cannot expect empty string", name)
		}
	case bool:
	case float64:
		if math.Trunc(val) != val {
			return fmt.Errorf("flag %q numeric expectation must be an integer, got %v", name, val)
		}
	case int:
	case []any:
		if len(val) == 0 {
			return fmt.Errorf("flag %q list expectation cannot be empty", name)
		}
		for _, item := range val {
			s, ok := item.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return fmt.Errorf("flag %q list entries must be non-empty strings", name)
			}
		}
	case []string:
		if len(val) == 0 {
			return fmt.Errorf("flag %q list expectation cannot be empty", name)
		}
	case map[string]any:
		r, err := parseRangeMap(val)
		if err != nil {
			return fmt.Errorf("flag %q: %w", name, err)
		}
		if err := validateIntRange(&r); err != nil {
			return fmt.Errorf("flag %q: %w", name, err)
		}
	default:
		return fmt.Errorf("flag %q has unsupported expectation type %T", name, v)
	}
	return nil
}

func parseRangeMap(m map[string]any) (IntRange, error) {
	var r IntRange
	for k, v := range m {
		n, ok := asInt(v)
		if !ok {
			return r, fmt.Errorf("range field %q must be integer", k)
		}
		switch k {
		case "min":
			r.Min = &n
		case "max":
			r.Max = &n
		default:
			return r, fmt.Errorf("unknown range key %q", k)
		}
	}
	return r, nil
}

func validateIntRange(r *IntRange) error {
	if r.Min == nil && r.Max == nil {
		return fmt.Errorf("range requires min and/or max")
	}
	if r.Min != nil && r.Max != nil && *r.Min > *r.Max {
		return fmt.Errorf("range min %d > max %d", *r.Min, *r.Max)
	}
	return nil
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if math.Trunc(n) == n {
			return int(n), true
		}
	}
	return 0, false
}

func filterCases(cases []TestCase, onlyCSV string, limit int) ([]TestCase, error) {
	onlyCSV = strings.TrimSpace(onlyCSV)
	out := cases
	if onlyCSV != "" {
		wanted := make(map[string]bool)
		for _, id := range strings.Split(onlyCSV, ",") {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				wanted[trimmed] = true
			}
		}
		out = nil
		for _, tc := range cases {
			if wanted[tc.ID] {
				out = append(out, tc)
				delete(wanted, tc.ID)
			}
		}
		if len(wanted) > 0 {
			return nil, fmt.Errorf("unknown case IDs in --only/--ids: %v", wanted)
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no test cases matched --only/--ids=%q", onlyCSV)
		}
	}
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}
