package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"ccnu-kb-cli/internal/evalrun"
)

// Only journaled attempts belong to a batch. Standalone exports have no journal.
func (cfg *Config) indexReplay() error {
	if filepath.Base(cfg.TracesDir) != "traces" {
		return nil
	}
	path := filepath.Join(filepath.Dir(filepath.Clean(cfg.TracesDir)), "results.jsonl")
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "plan.json")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	cfg.replayIndex = map[string]EvalResult{}
	return evalrun.ReadJournal(path, func(r EvalResult) error {
		if r.RepeatIndex == cfg.ReplayRound && (cfg.ReplayAttempt == 0 || cfg.ReplayAttempt == r.Attempt) && r.Attempt > cfg.replayIndex[r.ID].Attempt {
			if r.TracePath != "traces/"+traceName(r.ID, r.RepeatIndex, r.Attempt) || r.TraceSHA256 == "" {
				return fmt.Errorf("invalid replay reference for %s", r.ID)
			}
			cfg.replayIndex[r.ID] = r
		}
		return nil
	})
}

func invalidReplay(err error) Trace {
	tr := executionError("replay", err)
	tr.ParseError = true
	return tr
}

func runReplay(cfg Config, tc TestCase) Trace {
	round, attempt := max(1, cfg.ReplayRound), cfg.ReplayAttempt
	if cfg.replayIndex != nil {
		r, ok := cfg.replayIndex[tc.ID]
		if !ok {
			return executionError("replay", fmt.Errorf("no recorded trace for %s round %d attempt %d", tc.ID, round, attempt))
		}
		return replayArchive(cfg, tc.ID, round, r.Attempt, r.TraceSHA256)
	}
	entries, err := os.ReadDir(filepath.Join(cfg.TracesDir, tc.ID))
	if err == nil {
		if attempt == 0 {
			for _, entry := range entries {
				var i, j int
				if _, err := fmt.Sscanf(entry.Name(), "%d-%d.json", &i, &j); err == nil && i == round && j > attempt && entry.Name() == filepath.Base(traceName(tc.ID, i, j)) {
					attempt = j
				}
			}
		}
		return replayArchive(cfg, tc.ID, round, attempt, "")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return executionError("replay", err)
	}
	if round != 1 || attempt > 1 {
		return executionError("replay", fmt.Errorf("missing trace for %s round %d attempt %d", tc.ID, round, attempt))
	}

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
				return invalidReplay(fmt.Errorf("invalid trace %s: %w", path, err))
			}
			if saved.Runner != "" || saved.RawTrace != "" || len(saved.CLICalls) > 0 {
				return saved
			}
			var event map[string]any
			if json.Unmarshal(data, &event) != nil || (getString(event, "type") == "" && getString(event, "event") == "") {
				return invalidReplay(fmt.Errorf("unrecognized trace %s", path))
			}
			data, _ = json.Marshal(event)
		}
		if ext == ".jsonl" {
			for _, line := range bytes.Split(data, []byte("\n")) {
				line = bytes.TrimSpace(line)
				if len(line) > 0 && (line[0] != '{' || !json.Valid(line)) {
					return invalidReplay(fmt.Errorf("invalid JSONL trace %s", path))
				}
			}
		}
		return ParseTrace("replay", string(data), "", cfg.SkillName, cfg.SkillPath)
	}
	return executionError("replay", fmt.Errorf("trace file not found for %s in %s", tc.ID, cfg.TracesDir))
}

func replayArchive(cfg Config, id string, round, attempt int, digest string) Trace {
	path := filepath.Join(cfg.TracesDir, traceName(id, round, attempt))
	data, err := os.ReadFile(path)
	if err != nil {
		return executionError("replay", err)
	}
	if digest != "" && evalrun.Digest(data) != digest {
		return invalidReplay(fmt.Errorf("trace digest mismatch: %s", path))
	}
	var tr Trace
	if err := json.Unmarshal(data, &tr); err != nil {
		return invalidReplay(fmt.Errorf("invalid trace %s: %w", path, err))
	}
	return tr
}
