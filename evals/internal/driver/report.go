package driver

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

func finishBatch(cfg Config, dir, path string, results []EvalResult) error {
	if err := writeResults(path, results); err != nil {
		return err
	}
	if cfg.OutputPath != "" && cfg.OutputPath != path {
		if err := writeResults(cfg.OutputPath, results); err != nil {
			return err
		}
	}
	counts := map[string]int{"passed": 0, "failed": 0, "error": 0, "timeout": 0}
	for _, r := range results {
		counts[r.Status]++
	}
	passRate := printSummary(results, path, counts)
	if err := evalrun.WriteJSON(filepath.Join(dir, "summary.json"), map[string]any{"total": len(results), "counts": counts, "pass_rate": passRate}); err != nil {
		return err
	}
	if counts["error"]+counts["timeout"] > 0 {
		return fmt.Errorf("%d execution errors, %d timeouts", counts["error"], counts["timeout"])
	}
	if passRate < cfg.FailUnder {
		return fmt.Errorf("pass rate %.1f%% is below --fail-under %.1f%%", passRate, cfg.FailUnder)
	}
	return nil
}

func printCaseLine(r EvalResult) {
	status := strings.ToUpper(r.Status)
	if r.Status == "passed" {
		status = "PASS"
	} else if r.Status == "failed" {
		status = "FAIL"
	}
	fmt.Printf("[%s] %-6s %-13s trigger=%-5v skill_loaded=%-5v cli_calls=%d (%dms)\n",
		status, r.ID, r.Category, r.ShouldTrigger, r.SkillLoaded, len(r.CLICalls), r.DurationMs)
	for _, reason := range r.FailureReasons {
		fmt.Printf("       -> %s\n", reason)
	}
}

func printSummary(results []EvalResult, outputPath string, counts map[string]int) float64 {
	total := len(results)
	passed := 0
	triggerPassed := 0
	cliPassed := 0

	type catStat struct {
		passed int
		total  int
	}
	byCat := make(map[string]*catStat)

	for _, r := range results {
		if r.Passed {
			passed++
		}
		if r.TriggerCheck.Passed {
			triggerPassed++
		}
		if r.CLICheck.Passed {
			cliPassed++
		}
		st, ok := byCat[r.Category]
		if !ok {
			st = &catStat{}
			byCat[r.Category] = st
		}
		st.total++
		if r.Passed {
			st.passed++
		}
	}

	overallRate := 0.0
	if total > 0 {
		overallRate = float64(passed) * 100.0 / float64(total)
	}

	fmt.Println(strings.Repeat("-", 72))
	fmt.Printf("Eval Results Saved : %s\n", outputPath)
	fmt.Printf("Cases              : passed=%d failed=%d error=%d timeout=%d\n", counts["passed"], counts["failed"], counts["error"], counts["timeout"])
	fmt.Printf("Trigger Check      : %d/%d (%.1f%%)\n", triggerPassed, total, pct(triggerPassed, total))
	fmt.Printf("CLI Check          : %d/%d (%.1f%%)\n", cliPassed, total, pct(cliPassed, total))

	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		st := byCat[c]
		fmt.Printf("  %-16s : %d/%d (%.1f%%)\n", c, st.passed, st.total, pct(st.passed, st.total))
	}

	fmt.Printf("Overall Pass Rate  : %d/%d (%.1f%%)\n", passed, total, overallRate)
	fmt.Println(strings.Repeat("-", 72))
	return overallRate
}

func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(n) * 100.0 / float64(total)
}
