package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func runReplay(cfg Config, tc TestCase) Trace {
	for _, ext := range []string{".json", ".jsonl", ".log", ".txt"} {
		path := filepath.Join(cfg.TracesDir, tc.ID+ext)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return executionError("replay", err)
		}
		if ext == ".json" {
			var saved Trace
			if err := json.Unmarshal(data, &saved); err != nil {
				return executionError("replay", fmt.Errorf("invalid trace %s: %w", path, err))
			}
			if saved.Runner != "" || saved.RawTrace != "" || len(saved.CLICalls) > 0 {
				return saved
			}
			var event map[string]any
			if json.Unmarshal(data, &event) != nil || getString(event, "type") == "" {
				return executionError("replay", fmt.Errorf("unrecognized trace %s", path))
			}
			data, _ = json.Marshal(event)
		}
		if ext == ".jsonl" {
			for _, line := range bytes.Split(data, []byte("\n")) {
				line = bytes.TrimSpace(line)
				if len(line) > 0 && (line[0] != '{' || !json.Valid(line)) {
					return executionError("replay", fmt.Errorf("invalid JSONL trace %s", path))
				}
			}
		}
		return ParseTrace("replay", string(data), "", cfg.SkillName, cfg.SkillPath)
	}
	return executionError("replay", fmt.Errorf("trace file not found for %s in %s", tc.ID, cfg.TracesDir))
}
