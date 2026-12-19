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
		CLICalls:           trace.CLICalls,
		FinalOutput:        trace.FinalOutput,
		RawTrace:           trace.RawTrace,
		Runner:             trace.Runner,
		RunnerExitCode:     trace.RunnerExitCode,
	}
	if res.CLICalls == nil {
		res.CLICalls = []CLICall{}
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
		if strings.Contains(strings.ToLower(trace.RunnerError), "timeout") || strings.Contains(trace.RunnerError, "deadline exceeded") {
			res.Status = "timeout"
		}
		reason := fmt.Sprintf("runner_error: %s", trace.RunnerError)
		res.TriggerCheck = CheckResult{Passed: false, Reason: reason}
		res.CLICheck = CheckResult{Passed: false, Reason: reason}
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
	}
	return res
}

func evaluateTrigger(tc TestCase, trace Trace, skillName string) CheckResult {
	if tc.ShouldTrigger && !trace.SkillLoaded {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("trigger_miss: expected skill %q to be loaded, but no skill load event was found in trace", skillName),
		}
	}
	if !tc.ShouldTrigger && trace.SkillLoaded {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("false_trigger: expected skill %q NOT to be loaded, but trace loaded it (%s)", skillName, strings.Join(trace.SkillEvidence, ", ")),
		}
	}
	if tc.ShouldTrigger {
		return CheckResult{Passed: true, Reason: "skill loaded as expected"}
	}
	return CheckResult{Passed: true, Reason: "skill not loaded as expected"}
}

func evaluateCLI(tc TestCase, trace Trace) CheckResult {
	// Negative cases: must NOT invoke kbctl (other repo commands like `go test` are permitted).
	if !tc.ShouldTrigger {
		var kbctlCmds []string
		for _, c := range trace.CLICalls {
			if isKbctlCommand(c.Command) {
				kbctlCmds = append(kbctlCmds, c.Command)
			}
		}
		if len(kbctlCmds) > 0 {
			return CheckResult{
				Passed: false,
				Reason: fmt.Sprintf("unexpected_kbctl_on_negative: should_trigger is false, but kbctl was executed: %v", kbctlCmds),
			}
		}
		return CheckResult{Passed: true, Reason: "no kbctl command executed on negative case"}
	}

	// Clarify-first cases (should_trigger=true, expected_cli_pattern=null):
	// agent should clarify with the user rather than executing an invalid kbctl command.
	if tc.ExpectedCLIPattern == nil || strings.TrimSpace(*tc.ExpectedCLIPattern) == "" {
		var kbctlCmds []string
		for _, c := range trace.CLICalls {
			if isKbctlCommand(c.Command) {
				kbctlCmds = append(kbctlCmds, c.Command)
			}
		}
		if len(kbctlCmds) > 0 {
			return CheckResult{
				Passed: false,
				Reason: fmt.Sprintf("unexpected_cli_call: expected clarification without running kbctl, but executed: %v", kbctlCmds),
			}
		}
		if strings.TrimSpace(trace.FinalOutput) == "" {
			return CheckResult{Reason: "missing_clarification: expected a nonempty reply"}
		}
		return CheckResult{Passed: true, Reason: "no kbctl command executed (clarification case)"}
	}

	// Triggered cases expecting a matching kbctl CLI command with exit code 0.
	pattern := *tc.ExpectedCLIPattern
	rx, err := regexp.Compile(pattern)
	if err != nil {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("invalid_expected_cli_pattern: %v", err),
		}
	}

	if len(trace.CLICalls) == 0 {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("missing_cli_call: expected a command matching /%s/, but no CLI command was executed", pattern),
		}
	}

	var matchedCalls []CLICall
	var executed []string
	for _, call := range trace.CLICalls {
		executed = append(executed, call.Command)
		parts := evalrun.Commands(call.Command)
		if len(parts) > 0 {
			last := parts[len(parts)-1]
			if evalrun.IsKB(last) && rx.MatchString(last) {
				matchedCalls = append(matchedCalls, call)
			}
		}
	}

	if len(matchedCalls) == 0 {
		return CheckResult{
			Passed: false,
			Reason: fmt.Sprintf("cli_pattern_mismatch: no executed command matched /%s/; executed: %v", pattern, executed),
		}
	}

	var badExits []string
	for _, m := range matchedCalls {
		if m.ExitCode != nil && *m.ExitCode == 0 {
			return CheckResult{
				Passed: true,
				Reason: fmt.Sprintf("matched command %q exited with code 0", m.Command),
			}
		}
		if m.ExitCode == nil {
			badExits = append(badExits, fmt.Sprintf("%q (exit_code=unknown)", m.Command))
		} else {
			badExits = append(badExits, fmt.Sprintf("%q (exit_code=%d)", m.Command, *m.ExitCode))
		}
	}

	return CheckResult{
		Passed: false,
		Reason: fmt.Sprintf("cli_nonzero_exit: matched command(s) did not exit with code 0: %s", strings.Join(badExits, "; ")),
	}
}

func isKbctlCommand(cmd string) bool {
	for _, part := range evalrun.Commands(cmd) {
		if evalrun.IsKB(part) {
			return true
		}
	}
	return false
}
