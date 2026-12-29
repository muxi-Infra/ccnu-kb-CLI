package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

type comparison struct {
	Summary             summary            `json:"summary"`
	Delta               float64            `json:"first_delta_pp"`
	AvgCLICallsExpDelta float64            `json:"avg_cli_calls_expected_delta"`
	AvgAgentMsDelta     float64            `json:"avg_agent_duration_ms_delta"`
	CaseDeltas          map[string]float64 `json:"case_deltas_pp"`
}

func compareRuns(cfg Config) error {
	if cfg.existing() || cfg.RunID != "" || cfg.Repeat > 1 || cfg.OnlyIDs != "" {
		return errors.New("--compare does not execute or filter cases")
	}
	if cfg.RunsDir == "" {
		cfg.RunsDir = filepath.Join("evals", "runs")
	}
	ids := strings.Split(cfg.Compare, ",")
	if len(ids) < 2 {
		return errors.New("--compare requires at least two run IDs")
	}
	seen := map[string]bool{}
	var runs []comparison
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if !evalrun.ValidID(id) || seen[id] {
			return fmt.Errorf("invalid or duplicate run ID %q", id)
		}
		seen[id] = true
		batchDir := filepath.Join(cfg.RunsDir, id)
		data, err := os.ReadFile(filepath.Join(batchDir, "summary.json"))
		if err != nil {
			return fmt.Errorf("read completed batch %q: %w", id, err)
		}
		var s summary
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("invalid summary for %s: %w", id, err)
		}
		if s.RunID != id || s.Dataset == "" || s.Rounds < 1 || len(s.Cases) == 0 || s.Total != len(s.Cases)*s.Rounds {
			return fmt.Errorf("incomplete or unsupported summary for %s", id)
		}
		hydrateSummaryEfficiency(batchDir, &s)
		base := &s
		if len(runs) > 0 {
			base = &runs[0].Summary
		}
		if base.Dataset != s.Dataset || len(base.Cases) != len(s.Cases) {
			return fmt.Errorf("dataset or case selection mismatch for %s", id)
		}
		run := comparison{
			Summary:             s,
			Delta:               s.FirstRate - base.FirstRate,
			AvgCLICallsExpDelta: s.AvgCLICallsExpected - base.AvgCLICallsExpected,
			AvgAgentMsDelta:     s.AvgAgentDurationMs - base.AvgAgentDurationMs,
			CaseDeltas:          map[string]float64{},
		}
		for i, c := range s.Cases {
			if c.ID != base.Cases[i].ID || len(c.First) != s.Rounds || len(c.Final) != s.Rounds {
				return fmt.Errorf("incomplete or mismatched cases for %s", id)
			}
			run.CaseDeltas[c.ID] = c.FirstRate - base.Cases[i].FirstRate
		}
		runs = append(runs, run)
	}
	for _, r := range runs {
		s := r.Summary
		fmt.Printf("%s runner=%s model=%q skill=%q sha=%q mock=%t rounds=%d first=%.1f%% (%+.1f pp) final=%.1f%% unstable=%d command=%d/%d avg_cli=%.1f (%+.1f) agent_avg=%.1fs (%+.1fs) infra=%.1f%%\n",
			s.RunID, s.Runner, s.Model, s.SkillVersion, s.Skill[:min(12, len(s.Skill))], s.Mock, s.Rounds,
			s.FirstRate, r.Delta, s.FinalRate, s.Stability["unstable"], s.MatchedCommands, s.ExpectedCommands,
			s.AvgCLICallsExpected, r.AvgCLICallsExpDelta, s.AvgAgentDurationMs/1000.0, r.AvgAgentMsDelta/1000.0, s.InfraRate)
		for _, c := range s.Cases {
			if d := r.CaseDeltas[c.ID]; d != 0 || c.Stability == "unstable" {
				fmt.Printf("  %s first=%.1f%% (%+.1f pp)\n", c.ID, c.FirstRate, d)
			}
		}
	}
	if cfg.OutputPath != "" {
		return evalrun.WriteJSON(cfg.OutputPath, runs)
	}
	return nil
}
