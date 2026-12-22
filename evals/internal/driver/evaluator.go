package driver

import (
	"fmt"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

const (
	maxToolOutputPerStreamRunes = 6000
	maxToolOutputTotalRunes     = 16000
)

// EvaluateCase applies Layer-1 deterministic hard assertions to one (TestCase, Trace) pair:
//  1. Runner execution integrity
//  2. Skill trigger check (trace.SkillLoaded == tc.ShouldTrigger)
//  3. Structured CLI command & exit code 0 check
func EvaluateCase(tc TestCase, trace Trace, skillName string) EvalResult {
	res := EvalResult{
		ID:              tc.ID,
		Category:        tc.Category,
		Input:           tc.Input,
		ShouldTrigger:   tc.ShouldTrigger,
		ExpectedCLI:     tc.ExpectedCLI,
		UseJudge:        tc.UseJudge,
		GradingCriteria: tc.GradingCriteria,
		FailureReasons:  []string{},
		SkillLoaded:     trace.SkillLoaded,
		SkillEvidence:   trace.SkillEvidence,
		CLICalls:        make([]CLICall, 0, len(trace.CLICalls)),
		Runner:          trace.Runner,
		RunnerExitCode:  trace.RunnerExitCode,
	}
	for _, c := range trace.CLICalls {
		res.CLICalls = append(res.CLICalls, CLICall{Command: c.Command, ExitCode: c.ExitCode})
	}
	if tc.UseJudge {
		res.ToolOutput = BuildToolOutput(trace)
		res.FinalAnswer = strings.TrimSpace(trace.FinalOutput)
	}

	// Rule 0: Runner infrastructure failure check.
	if trace.RunnerExitCode != 0 && trace.RunnerError == "" {
		trace.RunnerError = fmt.Sprintf("runner exited with code %d", trace.RunnerExitCode)
	}
	if trace.RunnerError == "" && !trace.SkillLoaded && len(trace.CLICalls) == 0 && strings.TrimSpace(trace.FinalOutput) == "" {
		trace.RunnerError = "empty or unrecognized trace"
	}
	if trace.RunnerError != "" {
		res.Status = "error"
		res.FailureType = "runner_error"
		if trace.ParseError || trace.RunnerError == "empty or unrecognized trace" {
			res.FailureType = "trace_parse_error"
		}
		if strings.Contains(strings.ToLower(trace.RunnerError), "timeout") || strings.Contains(trace.RunnerError, "deadline exceeded") {
			res.Status = "timeout"
			res.FailureType = "timeout"
		}
		reason := fmt.Sprintf("runner_error: %s", trace.RunnerError)
		res.TriggerCheck = CheckResult{FailureType: res.FailureType, Reason: reason}
		res.CLICheck = CheckResult{FailureType: res.FailureType, Reason: reason}
		// A timeout can follow a completed command. Preserve that evidence
		// for the command match metric without passing the interrupted turn.
		if res.Status == "timeout" && tc.ExpectedCLI != nil {
			res.CLICheck.CommandMatched = evaluateCLI(tc, trace).CommandMatched
		}
		res.FailureReasons = append(res.FailureReasons, reason)
		res.Passed = false
		return res
	}

	// Rule 1: Skill Trigger Assertion.
	res.TriggerCheck = evaluateTrigger(tc, trace, skillName)
	if !res.TriggerCheck.Passed {
		res.FailureReasons = append(res.FailureReasons, res.TriggerCheck.Reason)
	}

	// Rule 2: Structured CLI Command & Exit Code Assertion.
	res.CLICheck = evaluateCLI(tc, trace)
	if !res.CLICheck.Passed {
		res.FailureReasons = append(res.FailureReasons, res.CLICheck.Reason)
	}

	res.Passed = res.TriggerCheck.Passed && res.CLICheck.Passed
	res.Status = "failed"
	if res.Passed {
		res.Status = "passed"
	} else if k := res.CLICheck.FailureType; k == "network_error" || k == "service_unavailable" {
		res.Status = "error"
		res.FailureType = k
	} else if !res.TriggerCheck.Passed {
		res.FailureType = res.TriggerCheck.FailureType
	} else {
		res.FailureType = res.CLICheck.FailureType
	}
	return res
}

// ShouldRunJudge checks whether Layer-2 LLM-as-a-Judge preconditions are met for a case.
// Returns (shouldRun, skipReason).
func ShouldRunJudge(tc TestCase, res EvalResult, trace Trace, skipJudge bool) (bool, string) {
	if !tc.UseJudge {
		return false, "use_judge is false (negative case, code assertions only)"
	}
	if skipJudge {
		return false, "skipped via --skip-judge"
	}
	if res.Status == "error" || res.Status == "timeout" {
		return false, fmt.Sprintf("precondition unmet: layer-1 status=%s (%s)", res.Status, res.FailureType)
	}
	if !res.TriggerCheck.Passed {
		return false, fmt.Sprintf("precondition unmet: trigger_check failed (%s)", res.TriggerCheck.FailureType)
	}
	if !res.CLICheck.Passed {
		return false, fmt.Sprintf("precondition unmet: cli_check failed (%s)", res.CLICheck.FailureType)
	}
	if strings.TrimSpace(trace.FinalOutput) == "" {
		return false, "precondition unmet: empty final_output"
	}
	return true, ""
}

// ApplyJudgeResult merges a Layer-2 JudgeResult into the EvalResult.
// A judge_error is recorded as Status="error", FailureType="judge_error" (not business FAIL).
func ApplyJudgeResult(res *EvalResult, jr JudgeResult) {
	copyJR := jr
	res.JudgeCheck = &copyJR
	switch jr.Status {
	case "passed", "skipped":
		// Keep Layer-1 outcome intact.
	case "failed":
		res.Passed = false
		res.Status = "failed"
		res.FailureType = "judge_fail"
		msg := "judge_fail: " + strings.TrimSpace(jr.Reasoning)
		if strings.TrimSpace(jr.Reasoning) == "" {
			msg = "judge_fail: " + jr.Reason
		}
		res.FailureReasons = append(res.FailureReasons, msg)
	case "error":
		res.Passed = false
		res.Status = "error"
		res.FailureType = "judge_error"
		msg := "judge_error: " + jr.Reason
		res.FailureReasons = append(res.FailureReasons, msg)
	}
}

// BuildToolOutput formats all kbctl invocations' actual stdout/stderr for the LLM Judge.
// Multiple invocations are concatenated in order; overly long streams are truncated with
// an explicit marker rather than silently dropped.
func BuildToolOutput(trace Trace) string {
	var sections []string
	callIdx := 0
	for _, call := range trace.CLICalls {
		parts := evalrun.Commands(call.Command)
		hasBusinessKB := false
		for _, part := range parts {
			if evalrun.IsKB(part) && !evalrun.IsHelp(part) {
				hasBusinessKB = true
				break
			}
		}
		if !hasBusinessKB {
			continue
		}
		callIdx++
		codeStr := "unknown"
		if call.ExitCode != nil {
			codeStr = fmt.Sprint(*call.ExitCode)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "[调用 #%d] 命令: %s | exit_code=%s\n", callIdx, strings.TrimSpace(call.Command), codeStr)
		if stdin := strings.TrimSpace(call.Stdin); stdin != "" {
			fmt.Fprintf(&b, "stdin: %s\n", truncateWithMarker(stdin, 2000))
		}
		stdout := strings.TrimSpace(call.Stdout)
		stderr := strings.TrimSpace(call.Stderr)
		if stdout != "" {
			fmt.Fprintf(&b, "stdout: %s\n", truncateWithMarker(stdout, maxToolOutputPerStreamRunes))
		}
		if stderr != "" {
			fmt.Fprintf(&b, "stderr: %s\n", truncateWithMarker(stderr, maxToolOutputPerStreamRunes))
		}
		if stdout == "" && stderr == "" {
			b.WriteString("(无 stdout/stderr 输出)\n")
		}
		sections = append(sections, strings.TrimRight(b.String(), "\n"))
	}
	if len(sections) == 0 {
		return "(未执行任何 kbctl 业务命令，无工具输出)"
	}
	joined := strings.Join(sections, "\n\n")
	return truncateWithMarker(joined, maxToolOutputTotalRunes)
}

func truncateWithMarker(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return fmt.Sprintf("%s\n[...已截断，原长 %d 字符，仅保留前 %d 字符...]", string(runes[:maxRunes]), len(runes), maxRunes)
}

func evaluateTrigger(tc TestCase, trace Trace, skillName string) CheckResult {
	if tc.ShouldTrigger && !trace.SkillLoaded {
		return CheckResult{
			FailureType: "trigger_miss",
			Reason:      fmt.Sprintf("trigger_miss: expected skill %q to be loaded, but no skill load event was found in trace", skillName),
		}
	}
	if !tc.ShouldTrigger && trace.SkillLoaded {
		return CheckResult{
			FailureType: "false_trigger",
			Reason:      fmt.Sprintf("false_trigger: expected skill %q NOT to be loaded, but trace loaded it (%s)", skillName, strings.Join(trace.SkillEvidence, ", ")),
		}
	}
	if tc.ShouldTrigger {
		return CheckResult{Passed: true, Reason: "skill loaded as expected"}
	}
	return CheckResult{Passed: true, Reason: "skill not loaded as expected"}
}

func failedCheck(kind, msg string) CheckResult {
	return CheckResult{FailureType: kind, Reason: kind + ": " + msg}
}

func evaluateCLI(tc TestCase, trace Trace) CheckResult {
	// Case A: Negative cases (should_trigger: false, expected_cli: null) -> forbid ANY kbctl call.
	// Case B: Clarification/refusal edge cases (should_trigger: true, expected_cli: null, e.g. ec-01/ec-05)
	//         -> forbid any business kbctl call (help allowed), and require non-empty final output.
	if !tc.ShouldTrigger || tc.ExpectedCLI == nil {
		for _, call := range trace.CLICalls {
			for _, part := range evalrun.Commands(call.Command) {
				if !evalrun.IsKB(part) {
					continue
				}
				if !tc.ShouldTrigger {
					return failedCheck("unexpected_kbctl_on_negative", part)
				}
				if !evalrun.IsHelp(part) {
					return failedCheck("unexpected_cli_call", part)
				}
			}
		}
		if tc.ShouldTrigger && strings.TrimSpace(trace.FinalOutput) == "" {
			return failedCheck("missing_clarification", "expected a nonempty reply")
		}
		return CheckResult{Passed: true, Reason: "no prohibited kbctl command executed"}
	}

	if len(trace.CLICalls) == 0 {
		return failedCheck("missing_cli_call", "no CLI command was executed")
	}

	result := failedCheck("cli_param_mismatch", "no business kbctl command matched expected_cli")
	var lastMismatch string

	for _, call := range trace.CLICalls {
		// The shell reports the exit status of the last segment only.
		parts, pipedFlags := evalrun.SplitWithPipes(call.Command)
		if len(parts) == 0 {
			continue
		}
		lastIdx := len(parts) - 1
		last := parts[lastIdx]
		if !evalrun.IsKB(last) || evalrun.IsHelp(last) {
			// A trailing shell command masks kbctl's exit status. Only
			// attribute a structured error if there is a single business kbctl call.
			var business string
			var businessIdx int
			for idx, part := range parts {
				if evalrun.IsKB(part) && !evalrun.IsHelp(part) {
					if business != "" {
						business = ""
						break
					}
					business = part
					businessIdx = idx
				}
			}
			if business != "" {
				upstream, isPiped := pipelineUpstreamSegments(parts, pipedFlags, businessIdx)
				parsed, err := parseKBCommand(business, call.Stdin, upstream, isPiped)
				if err == nil {
					if matched, _ := matchExpectedCLI(tc.ExpectedCLI, parsed); matched && (!result.CommandMatched || result.FailureType == "cli_nonzero_exit") {
						if kind := structuredFailure(call); kind != "" {
							result = failedCheck(kind, "matched command returned an error before the last shell segment")
							result.CommandMatched = true
						}
					}
				}
			}
			continue
		}

		upstream, isPiped := pipelineUpstreamSegments(parts, pipedFlags, lastIdx)
		parsed, err := parseKBCommand(last, call.Stdin, upstream, isPiped)
		if err != nil {
			lastMismatch = err.Error()
			continue
		}
		matched, mismatchReason := matchExpectedCLI(tc.ExpectedCLI, parsed)
		if !matched {
			lastMismatch = mismatchReason
			continue
		}

		kind := commandFailureForExpected(call, tc.ExpectedCLI)
		if kind == "" {
			return CheckResult{Passed: true, CommandMatched: true, Reason: "matching kbctl command succeeded"}
		}
		// Prefer a specific diagnostic over an unconfirmed follow-up call.
		if call.ExitCode == nil && result.CommandMatched {
			continue
		}
		code := "unknown"
		if call.ExitCode != nil {
			code = fmt.Sprint(*call.ExitCode)
		}
		result = failedCheck(kind, fmt.Sprintf("matched command did not succeed (exit_code=%s)", code))
		result.CommandMatched = true
	}

	if !result.CommandMatched && lastMismatch != "" {
		result = failedCheck("cli_param_mismatch", lastMismatch)
	}
	return result
}
