package driver

import (
	"fmt"
	"path/filepath"
	"slices"

	"ccnu-kb-cli/internal/evalrun"
)

type caseSummary struct {
	ID        string   `json:"id"`
	First     []string `json:"first_statuses"`
	Final     []string `json:"final_statuses"`
	FirstRate float64  `json:"first_attempt_pass_rate"`
	FinalRate float64  `json:"final_pass_rate"`
	Stability string   `json:"stability"`
}

type summary struct {
	RunID            string         `json:"run_id"`
	Runner           string         `json:"runner"`
	Model            string         `json:"model"`
	JudgeRunner      string         `json:"judge_runner,omitempty"`
	JudgeModel       string         `json:"judge_model,omitempty"`
	Skill            string         `json:"skill_sha256"`
	SkillVersion     string         `json:"skill_version"`
	Dataset          string         `json:"dataset_sha256"`
	Mock             bool           `json:"mock_kb_server"`
	Rounds           int            `json:"rounds"`
	Total            int            `json:"total"`
	Retries          int            `json:"retry_attempts"`
	Counts           map[string]int `json:"counts"`
	FirstCounts      map[string]int `json:"first_counts"`
	Failures         map[string]int `json:"first_failure_types"`
	TriggerPassed    int            `json:"trigger_passed"`
	TriggerRate      float64        `json:"trigger_accuracy"`
	CLIPassed        int            `json:"cli_passed"`
	CLIRate          float64        `json:"cli_param_accuracy"`
	JudgePassed      int            `json:"judge_passed"`
	JudgeFailed      int            `json:"judge_failed"`
	JudgeErrors      int            `json:"judge_errors"`
	JudgeSkipped     int            `json:"judge_skipped"`
	JudgeRate        float64        `json:"judge_accuracy"`
	PassRate         float64        `json:"pass_rate"`
	FirstRate        float64        `json:"first_attempt_pass_rate"`
	FinalRate        float64        `json:"final_pass_rate"`
	ExpectedCommands int            `json:"expected_commands"`
	MatchedCommands  int            `json:"first_matched_commands"`
	CommandRate      float64        `json:"first_command_match_rate"`
	InfraRate        float64        `json:"first_infrastructure_error_rate"`
	Stability        map[string]int `json:"stability"`
	Cases            []caseSummary  `json:"cases"`
}

func counts() map[string]int {
	return map[string]int{"passed": 0, "failed": 0, "error": 0, "timeout": 0}
}

func (h *history) summarize(m evalrun.Manifest) summary {
	s := summary{
		RunID: filepath.Base(h.dir), Runner: m.Runner, Model: m.Model,
		JudgeRunner: m.JudgeRunner, JudgeModel: m.JudgeModel,
		Skill: m.Skill, SkillVersion: m.SkillVersion, Dataset: m.Dataset, Mock: m.Mock,
		Rounds: h.plan.Rounds, Total: len(h.slots), Retries: len(h.rows) - len(h.slots),
		Counts: counts(), FirstCounts: counts(), Failures: map[string]int{},
		Stability: map[string]int{"always_passed": 0, "unstable": 0, "always_failed": 0},
		Cases:     make([]caseSummary, len(m.Cases)),
	}
	for i, t := range h.slots {
		s.FirstCounts[t.First.Status]++
		s.Counts[t.Last.Status]++
		if t.First.FailureType != "" {
			s.Failures[t.First.FailureType]++
		}
		if t.Last.TriggerCheck.Passed {
			s.TriggerPassed++
		}
		if t.Last.CLICheck.Passed {
			s.CLIPassed++
		}
		if jc := t.Last.JudgeCheck; jc != nil {
			switch jc.Status {
			case "passed":
				s.JudgePassed++
			case "failed":
				s.JudgeFailed++
			case "error":
				s.JudgeErrors++
			default:
				s.JudgeSkipped++
			}
		} else {
			s.JudgeSkipped++
		}
		if t.Case.ExpectedCLI != nil {
			s.ExpectedCommands++
			if t.First.CLICheck.CommandMatched {
				s.MatchedCommands++
			}
		}
		c := &s.Cases[i%len(s.Cases)]
		c.ID = t.Case.ID
		c.First = append(c.First, t.First.Status)
		c.Final = append(c.Final, t.Last.Status)
	}
	for i := range s.Cases {
		c := &s.Cases[i]
		c.FirstRate = statusRate(c.First)
		c.FinalRate = statusRate(c.Final)
		switch c.FirstRate {
		case 100:
			c.Stability = "always_passed"
		case 0:
			c.Stability = "always_failed"
		default:
			c.Stability = "unstable"
		}
		s.Stability[c.Stability]++
	}
	s.TriggerRate = pct(s.TriggerPassed, s.Total)
	s.CLIRate = pct(s.CLIPassed, s.Total)
	s.JudgeRate = pct(s.JudgePassed, s.JudgePassed+s.JudgeFailed)
	s.FirstRate = pct(s.FirstCounts["passed"], s.Total)
	s.FinalRate = pct(s.Counts["passed"], s.Total)
	s.PassRate = s.FinalRate
	s.CommandRate = pct(s.MatchedCommands, s.ExpectedCommands)
	s.InfraRate = pct(s.FirstCounts["error"]+s.FirstCounts["timeout"], s.Total)
	return s
}

func statusRate(status []string) float64 {
	n := 0
	for _, v := range status {
		if v == "passed" {
			n++
		}
	}
	return pct(n, len(status))
}

func (h *history) finish(cfg Config, m evalrun.Manifest) error {
	// Keep the journal append-only. Exports retain all attempts in dataset order.
	if cfg.OutputPath != "" {
		order := map[string]int{}
		for i, id := range m.Cases {
			order[id] = i
		}
		rows := slices.Clone(h.rows)
		slices.SortStableFunc(rows, func(a, b EvalResult) int {
			if a.RepeatIndex != b.RepeatIndex {
				return a.RepeatIndex - b.RepeatIndex
			}
			return order[a.ID] - order[b.ID]
		})
		if err := writeResults(cfg.OutputPath, rows); err != nil {
			return err
		}
	}
	s := h.summarize(m)
	if err := evalrun.WriteJSON(filepath.Join(h.dir, "summary.json"), s); err != nil {
		return err
	}
	final := make([]EvalResult, len(h.slots))
	for i := range h.slots {
		final[i] = h.slots[i].Last
	}
	reportPath := h.journal()
	if cfg.OutputPath != "" {
		reportPath = cfg.OutputPath + " (archive: " + h.journal() + ")"
	}
	printSummary(final, reportPath, s.Counts)
	fmt.Printf("Rounds=%d planned=%d retries=%d first=%.1f%% final=%.1f%%\n", s.Rounds, s.Total, s.Retries, s.FirstRate, s.FinalRate)
	fmt.Printf("First attempts: command match=%d/%d infrastructure errors=%.1f%% always passed=%d unstable=%d never passed=%d\n", s.MatchedCommands, s.ExpectedCommands, s.InfraRate, s.Stability["always_passed"], s.Stability["unstable"], s.Stability["always_failed"])
	for _, c := range s.Cases {
		if c.Stability == "unstable" {
			fmt.Printf("  %s first=%.1f%% rounds=%v\n", c.ID, c.FirstRate, c.First)
		}
	}
	if s.Counts["error"]+s.Counts["timeout"] > 0 {
		return fmt.Errorf("%d execution errors, %d timeouts", s.Counts["error"], s.Counts["timeout"])
	}
	if s.FirstRate < cfg.FailUnder {
		return fmt.Errorf("first-attempt pass rate %.1f%% is below --fail-under %.1f%%", s.FirstRate, cfg.FailUnder)
	}
	return nil
}
