package driver

// TestCase mirrors one JSONL record in evals/dataset.jsonl.
type TestCase struct {
	ID                 string  `json:"id"`
	Category           string  `json:"category"`
	Input              string  `json:"input"`
	ShouldTrigger      bool    `json:"should_trigger"`
	ExpectedCLIPattern *string `json:"expected_cli_pattern"`
}

// CLICall captures one shell/CLI invocation extracted from an execution trace.
type CLICall struct {
	Command  string `json:"command"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

// Trace is the normalized representation of one headless agent execution.
type Trace struct {
	Runner         string    `json:"runner"`
	RunnerExitCode int       `json:"runner_exit_code"`
	RunnerError    string    `json:"runner_error,omitempty"`
	SkillLoaded    bool      `json:"skill_loaded"`
	SkillEvidence  []string  `json:"skill_evidence,omitempty"`
	CLICalls       []CLICall `json:"cli_calls"`
	FinalOutput    string    `json:"final_output"`
	RawTrace       string    `json:"raw_trace"`
}

// CheckResult holds the outcome and explanation of a single code-based assertion.
type CheckResult struct {
	Passed bool   `json:"passed"`
	Reason string `json:"reason"`
}

// EvalResult mirrors one JSONL record written to a batch results.jsonl file.
type EvalResult struct {
	Status             string      `json:"status"`
	ID                 string      `json:"id"`
	Category           string      `json:"category"`
	Input              string      `json:"input"`
	ShouldTrigger      bool        `json:"should_trigger"`
	ExpectedCLIPattern *string     `json:"expected_cli_pattern"`
	Passed             bool        `json:"passed"`
	FailureReasons     []string    `json:"failure_reasons"`
	TriggerCheck       CheckResult `json:"trigger_check"`
	CLICheck           CheckResult `json:"cli_check"`
	SkillLoaded        bool        `json:"skill_loaded"`
	SkillEvidence      []string    `json:"skill_evidence,omitempty"`
	CLICalls           []CLICall   `json:"cli_calls"`
	FinalOutput        string      `json:"final_output"`
	RawTrace           string      `json:"raw_trace"`
	Runner             string      `json:"runner"`
	RunnerExitCode     int         `json:"runner_exit_code"`
	DurationMs         int64       `json:"duration_ms"`
}
