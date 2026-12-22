package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatasetSchema(t *testing.T) {
	const valid = `{"id":"a","category":"happy_path","input":"test","should_trigger":true,"expected_cli":{"subcommand":"ready"},"use_judge":true,"grading_criteria":"check ready"}`
	for _, tt := range []struct{ from, to string }{
		{"should_trigger", "should_triger"},
		{`"should_trigger":true,`, ""},
		{`"should_trigger":true`, `"should_trigger":null`},
		{`"should_trigger":true`, `"should_trigger":false`},
		{`,"expected_cli":{"subcommand":"ready"}`, ""},
		{`{"subcommand":"ready"}`, "null"},
		{`"ready"`, `"unknown"`},
		{`"use_judge":true`, `"use_judge":false`},
		{`"check ready"`, `" "`},
		{`"check ready"`, "null"},
		{`"test"`, `" "`},
		{"happy_path", "negative_case"},
		{"happy_path", "unknown"},
		{"}", "} {}"},
	} {
		if _, err := decodeCase(strings.Replace(valid, tt.from, tt.to, 1)); err == nil {
			t.Errorf("accepted %q -> %q", tt.from, tt.to)
		}
	}
	for _, second := range []string{valid, strings.Replace(valid, `"a"`, `"A"`, 1), strings.Replace(valid, `"a"`, `"../a"`, 1)} {
		path := filepath.Join(t.TempDir(), "data.jsonl")
		if err := os.WriteFile(path, []byte(valid+"\n"+second), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadDataset(path); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("expected line 2 error, got %v", err)
		}
	}
}

func TestFilterCasesWithLimit(t *testing.T) {
	cases := []TestCase{{ID: "hp-01"}, {ID: "hp-02"}, {ID: "ec-01"}, {ID: "nc-01"}}
	got, err := filterCases(cases, "hp-01,ec-01,nc-01", 2)
	if err != nil || len(got) != 2 || got[0].ID != "hp-01" || got[1].ID != "ec-01" {
		t.Fatalf("unexpected filtered cases: %+v, err=%v", got, err)
	}
	got, err = filterCases(cases, "", 3)
	if err != nil || len(got) != 3 {
		t.Fatalf("unexpected limited cases: %+v, err=%v", got, err)
	}
}
