package driver

import (
	"fmt"
	"regexp"
	"strings"

	"ccnu-kb-cli/internal/evalrun"
)

// EvaluateCase applies deterministic hard assertions to one (TestCase, Trace) pair:
//  1. Runner execution integrity
//  2. Skill trigger check (trace.SkillLoaded == tc.ShouldTrigger)
//  3. CLI command pattern & exit code 0 check
func EvaluateCase(tc TestCase, trace Trace, skillName string) EvalResult {
	res := EvalResult{
		ID:                 tc.ID,
		Category:           tc.Category,
		Input:              tc.Input,
		ShouldTrigger:      tc.ShouldTrigger,
		ExpectedCLIPattern: tc.ExpectedCLIPattern,
		FailureReasons:     []string{},
		SkillLoaded:        trace.SkillLoaded,
		SkillEvidence:      trace.SkillEvidence,
		CLICalls:           make([]CLICall, 0, len(trace.CLICalls)),
		Runner:             trace.Runner,
		RunnerExitCode:     trace.RunnerExitCode,
	}
	for _, c := range trace.CLICalls {
		res.CLICalls = append(res.CLICalls, CLICall{Command: c.Command, ExitCode: c.ExitCode})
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
		if res.Status == "timeout" && tc.ExpectedCLIPattern != nil {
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

	// Rule 2: CLI Command & Exit Code Assertion.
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
	if !tc.ShouldTrigger || tc.ExpectedCLIPattern == nil || strings.TrimSpace(*tc.ExpectedCLIPattern) == "" {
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
	rx, err := regexp.Compile(*tc.ExpectedCLIPattern)
	if err != nil {
		return failedCheck("invalid_expected_cli_pattern", err.Error())
	}
	if len(trace.CLICalls) == 0 {
		return failedCheck("missing_cli_call", "no CLI command was executed")
	}
	result := failedCheck("cli_pattern_mismatch", "no business command matched the expected pattern")
	for _, call := range trace.CLICalls {
		// The shell reports the exit status of the last segment only.
		parts, piped := evalrun.Split(call.Command)
		if len(parts) == 0 {
			continue
		}
		last := parts[len(parts)-1]
		if !evalrun.IsKB(last) || evalrun.IsHelp(last) {
			// A trailing shell command masks kbctl's exit status. Only
			// attribute a structured error if there is a single kbctl call.
			var business string
			for _, part := range parts {
				if evalrun.IsKB(part) && !evalrun.IsHelp(part) {
					if business != "" {
						business = ""
						break
					}
					business = part
				}
			}
			if business != "" && rx.MatchString(business) && (!result.CommandMatched || result.FailureType == "cli_nonzero_exit") {
				if kind := structuredFailure(call); kind != "" {
					result = failedCheck(kind, "matched command returned an error before the last shell segment")
					result.CommandMatched = true
				}
			}
			continue
		}
		if !rx.MatchString(last) && !((piped || call.Stdin != "") && rx.MatchString("| "+last)) {
			continue
		}
		kind := commandFailure(call)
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
	return result
}
