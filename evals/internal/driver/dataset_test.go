package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatasetSchema(t *testing.T) {
	const valid = `{"id":"a","category":"happy_path","input":"test","should_trigger":true,"expected_cli_pattern":"ready"}`
	for _, tt := range []struct{ from, to string }{
		{"should_trigger", "should_triger"}, {`"should_trigger":true,`, ""}, {"true", "null"}, {"true", "false"},
		{`,"expected_cli_pattern":"ready"`, ""}, {`"ready"`, "null"}, {"ready", " "}, {"ready", "["},
		{"test", " "}, {"happy_path", "negative_case"}, {"happy_path", "unknown"},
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
