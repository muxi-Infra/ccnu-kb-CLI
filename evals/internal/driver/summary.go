package driver

import (
	"fmt"
	"path/filepath"
	"slices"

	"ccnu-kb-cli/internal/evalrun"
)

type caseSummary struct {
	ID              string   `json:"id"`
	First           []string `json:"first_statuses"`
	Final           []string `json:"final_statuses"`
	FirstRate       float64  `json:"first_attempt_pass_rate"`
	FinalRate       float64  `json:"final_pass_rate"`
	Stability       string   `json:"stability"`
	FirstCLICalls   []int    `json:"first_cli_calls,omitempty"`
	FirstDurationMs []int64  `json:"first_duration_ms,omitempty"`
	FirstAgentMs    []int64  `json:"first_agent_duration_ms,omitempty"`
}

type summary struct {
	RunID               string         `json:"run_id"`
	Runner              string         `json:"runner"`
	Model               string         `json:"model"`
	JudgeRunner         string         `json:"judge_runner,omitempty"`
	JudgeModel          string         `json:"judge_model,omitempty"`
	Skill               string         `json:"skill_sha256"`
	SkillVersion        string         `json:"skill_version"`
	Dataset             string         `json:"dataset_sha256"`
	Mock                bool           `json:"mock_kb_server"`
	Rounds              int            `json:"rounds"`
	Total               int            `json:"total"`
	Retries             int            `json:"retry_attempts"`
	Counts              map[string]int `json:"counts"`
	FirstCounts         map[string]int `json:"first_counts"`
	Failures            map[string]int `json:"first_failure_types"`
	TriggerPassed       int            `json:"trigger_passed"`
	TriggerRate         float64        `json:"trigger_accuracy"`
	CLIPassed           int            `json:"cli_passed"`
	CLIRate             float64        `json:"cli_param_accuracy"`
	JudgePassed         int            `json:"judge_passed"`
	JudgeFailed         int            `json:"judge_failed"`
	JudgeErrors         int            `json:"judge_errors"`
	JudgeSkipped        int            `json:"judge_skipped"`
	JudgeRate           float64        `json:"judge_accuracy"`
	PassRate            float64        `json:"pass_rate"`
	FirstRate           float64        `json:"first_attempt_pass_rate"`
	FinalRate           float64        `json:"final_pass_rate"`
	ExpectedCommands    int            `json:"expected_commands"`
	MatchedCommands     int            `json:"first_matched_commands"`
	CommandRate         float64        `json:"first_command_match_rate"`
	InfraRate           float64        `json:"first_infrastructure_error_rate"`
	TotalCLICalls       int            `json:"total_cli_calls"`
	AvgCLICalls         float64        `json:"avg_cli_calls"`
	AvgCLICallsExpected float64        `json:"avg_cli_calls_expected"`
	MaxCLICalls         int            `json:"max_cli_calls"`
	MaxCLICallsCase     string         `json:"max_cli_calls_case,omitempty"`
	TotalDurationMs     int64          `json:"total_duration_ms"`
	AvgDurationMs       float64        `json:"avg_duration_ms"`
	P50DurationMs       int64          `json:"p50_duration_ms"`
	MaxDurationMs       int64          `json:"max_duration_ms"`
	MaxDurationCase     string         `json:"max_duration_case,omitempty"`
	AvgAgentDurationMs  float64        `json:"avg_agent_duration_ms"`
	AvgJudgeDurationMs  float64        `json:"avg_judge_duration_ms"`
	Stability           map[string]int `json:"stability"`
	Cases               []caseSummary  `json:"cases"`
}

func counts() map[string]int {
	return map[string]int{"passed": 0, "failed": 0, "error": 0, "timeout": 0}
}

func judgeDurationMs(r EvalResult) (int64, bool) {
	if r.JudgeCheck == nil || r.JudgeCheck.Status == "" || r.JudgeCheck.Status == "skipped" {
		return 0, false
	}
	return max(int64(0), r.JudgeCheck.DurationMs), true
}

func agentDurationMs(r EvalResult) int64 {
	dur := max(int64(0), r.DurationMs)
	jd, _ := judgeDurationMs(r)
	return max(int64(0), dur-jd)
}

func medianInt64(vals []int64) int64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := slices.Clone(vals)
	slices.Sort(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func avgFloat(sum int64, count int) float64 {
	if count == 0 {
		return 0
	}
	return float64(sum) / float64(count)
}

func applyFirstAttemptEfficiency(s *summary, firsts []EvalResult) {
	if len(firsts) == 0 {
		return
	}
	caseIdx := make(map[string]int, len(s.Cases))
	for i := range s.Cases {
		caseIdx[s.Cases[i].ID] = i
		s.Cases[i].FirstCLICalls = nil
		s.Cases[i].FirstDurationMs = nil
		s.Cases[i].FirstAgentMs = nil
	}
	s.TotalCLICalls = 0
	s.MaxCLICalls = 0
	s.MaxCLICallsCase = ""
	s.TotalDurationMs = 0
	s.MaxDurationMs = 0
	s.MaxDurationCase = ""

	var expectedCalls int64
	var expectedCount int
	var agentDurSum int64
	var judgeDurSum int64
	var judgeCount int
	durations := make([]int64, 0, len(firsts))

	for _, r := range firsts {
		calls := len(r.CLICalls)
		dur := max(int64(0), r.DurationMs)
		agentDur := agentDurationMs(r)
		if jd, ok := judgeDurationMs(r); ok {
			judgeDurSum += jd
			judgeCount++
		}

		s.TotalCLICalls += calls
		if calls > s.MaxCLICalls {
			s.MaxCLICalls = calls
			s.MaxCLICallsCase = r.ID
		}
		if r.ExpectedCLI != nil {
			expectedCalls += int64(calls)
			expectedCount++
		}

		s.TotalDurationMs += dur
		durations = append(durations, dur)
		if dur > s.MaxDurationMs {
			s.MaxDurationMs = dur
			s.MaxDurationCase = r.ID
		}
		agentDurSum += agentDur

		if idx, ok := caseIdx[r.ID]; ok {
			c := &s.Cases[idx]
			c.FirstCLICalls = append(c.FirstCLICalls, calls)
			c.FirstDurationMs = append(c.FirstDurationMs, dur)
			c.FirstAgentMs = append(c.FirstAgentMs, agentDur)
		}
	}

	s.AvgCLICalls = avgFloat(int64(s.TotalCLICalls), len(firsts))
	s.AvgCLICallsExpected = avgFloat(expectedCalls, expectedCount)
	s.AvgDurationMs = avgFloat(s.TotalDurationMs, len(firsts))
	s.P50DurationMs = medianInt64(durations)
	s.AvgAgentDurationMs = avgFloat(agentDurSum, len(firsts))
	s.AvgJudgeDurationMs = avgFloat(judgeDurSum, judgeCount)
}

func hydrateSummaryEfficiency(dir string, s *summary) {
	if s.TotalDurationMs > 0 || s.TotalCLICalls > 0 || len(s.Cases) == 0 {
		return
	}
	var firsts []EvalResult
	err := evalrun.ReadJournal(filepath.Join(dir, "results.jsonl"), func(r EvalResult) error {
		if r.Attempt == 1 {
			firsts = append(firsts, r)
		}
		return nil
	})
	if err != nil || len(firsts) == 0 {
		return
	}
	order := make(map[string]int, len(s.Cases))
	for i, c := range s.Cases {
		order[c.ID] = i
	}
	slices.SortStableFunc(firsts, func(a, b EvalResult) int {
		if a.RepeatIndex != b.RepeatIndex {
			return a.RepeatIndex - b.RepeatIndex
		}
		return order[a.ID] - order[b.ID]
	})
	applyFirstAttemptEfficiency(s, firsts)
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
	firsts := make([]EvalResult, 0, len(h.slots))
	for i, t := range h.slots {
		firstRow := t.First
		firstRow.ExpectedCLI = t.Case.ExpectedCLI
		firsts = append(firsts, firstRow)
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
	applyFirstAttemptEfficiency(&s, firsts)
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
	fmt.Printf("Efficiency (first attempts): cli_calls=%d (expected avg=%.1f, max=%d) agent_avg=%.1fs total_avg=%.1fs (p50=%.1fs, max=%.1fs)\n",
		s.TotalCLICalls, s.AvgCLICallsExpected, s.MaxCLICalls, s.AvgAgentDurationMs/1000.0, s.AvgDurationMs/1000.0, float64(s.P50DurationMs)/1000.0, float64(s.MaxDurationMs)/1000.0)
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
