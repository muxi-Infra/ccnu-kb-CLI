package driver

import (
	"fmt"
	"sort"
	"strings"
)

func printCaseLine(r EvalResult) {
	status := strings.ToUpper(r.Status)
	if r.Status == "passed" {
		status = "PASS"
	} else if r.Status == "failed" {
		status = "FAIL"
	} else if r.FailureType == "judge_error" {
		status = "JUDGE_ERR"
	}
	judgeLabel := "SKIP"
	if r.JudgeCheck != nil {
		switch r.JudgeCheck.Status {
		case "passed":
			judgeLabel = "PASS"
		case "failed":
			judgeLabel = "FAIL"
		case "error":
			judgeLabel = "ERROR"
		default:
			judgeLabel = "SKIP"
		}
	}
	fmt.Printf("[%s] %-6s %-13s round=%d attempt=%d trigger=%-5v cli=%-5v judge=%-5s cli_calls=%d (%dms)\n",
		status, r.ID, r.Category, r.RepeatIndex, r.Attempt, r.TriggerCheck.Passed, r.CLICheck.Passed, judgeLabel, len(r.CLICalls), r.DurationMs)
	for _, reason := range r.FailureReasons {
		fmt.Printf("       -> %s\n", reason)
	}
	if r.JudgeCheck != nil && r.JudgeCheck.Status == "passed" && r.JudgeCheck.Reasoning != "" {
		fmt.Printf("       [judge] PASS: %s\n", truncateStr(r.JudgeCheck.Reasoning, 160))
	}
}

func printSummary(results []EvalResult, outputPath string, counts map[string]int) float64 {
	total := len(results)
	passed := 0
	triggerPassed := 0
	cliPassed := 0
	judgePassed := 0
	judgeFailed := 0
	judgeErrors := 0
	judgeSkipped := 0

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
		if r.JudgeCheck != nil {
			switch r.JudgeCheck.Status {
			case "passed":
				judgePassed++
			case "failed":
				judgeFailed++
			case "error":
				judgeErrors++
			default:
				judgeSkipped++
			}
		} else {
			judgeSkipped++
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

	overallRate := pct(passed, total)
	judgeEvaluated := judgePassed + judgeFailed

	fmt.Println(strings.Repeat("-", 76))
	fmt.Printf("Eval Results Saved             : %s\n", outputPath)
	fmt.Printf("Cases                          : passed=%d failed=%d error=%d timeout=%d\n", counts["passed"], counts["failed"], counts["error"], counts["timeout"])
	fmt.Printf("触发准确率 (Code)              : %d/%d (%.1f%%)\n", triggerPassed, total, pct(triggerPassed, total))
	fmt.Printf("CLI 参数准确率 (Code)          : %d/%d (%.1f%%)\n", cliPassed, total, pct(cliPassed, total))
	if judgeEvaluated > 0 {
		fmt.Printf("最终回答准确率 (LLM Judge)     : %d/%d (%.1f%%) [passed=%d failed=%d]\n", judgePassed, judgeEvaluated, pct(judgePassed, judgeEvaluated), judgePassed, judgeFailed)
	} else {
		fmt.Printf("最终回答准确率 (LLM Judge)     : N/A (evaluated=0)\n")
	}
	fmt.Printf("Judge 异常/跳过明细            : judge_error=%d skipped=%d\n", judgeErrors, judgeSkipped)

	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		st := byCat[c]
		fmt.Printf("  %-28s : %d/%d (%.1f%%)\n", c, st.passed, st.total, pct(st.passed, st.total))
	}

	fmt.Printf("综合通过率 (Overall Pass Rate) : %d/%d (%.1f%%)\n", passed, total, overallRate)
	fmt.Println(strings.Repeat("-", 76))
	return overallRate
}

func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(n) * 100.0 / float64(total)
}
