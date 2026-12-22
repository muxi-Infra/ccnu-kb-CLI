package driver

// IntRange specifies inclusive numeric bounds for a flag or JSON integer field.
type IntRange struct {
	Min *int `json:"min,omitempty"`
	Max *int `json:"max,omitempty"`
}

// ExpectedJSONSpec validates SearchRequest fields passed via --input-json or --stdin.
type ExpectedJSONSpec struct {
	QueryAnyOf    []string  `json:"query_any_of,omitempty"`
	PoolsAll      []string  `json:"pools_all,omitempty"`
	DocTypesAll   []string  `json:"doc_types_all,omitempty"`
	AudiencesAll  []string  `json:"audiences_all,omitempty"`
	AuthorityMin  *int      `json:"authority_min,omitempty"`
	PageSize      *int      `json:"page_size,omitempty"`
	PageSizeRange *IntRange `json:"page_size_range,omitempty"`
}

// ExpectedCLI defines structured, order-independent expectations for a kbctl invocation.
type ExpectedCLI struct {
	Subcommand      string            `json:"subcommand"`
	QueryAnyOf      []string          `json:"query_any_of,omitempty"`
	ArgsContains    []string          `json:"args_contains,omitempty"`
	Flags           map[string]any    `json:"flags,omitempty"`
	InputModesAnyOf []string          `json:"input_modes_any_of,omitempty"`
	JSONBody        *ExpectedJSONSpec `json:"json_body,omitempty"`
	AllowExitCodes  []int             `json:"allow_exit_codes,omitempty"`
}

// TestCase mirrors one JSONL record in evals/dataset.jsonl.
type TestCase struct {
	ID              string       `json:"id"`
	Category        string       `json:"category"`
	Input           string       `json:"input"`
	ShouldTrigger   bool         `json:"should_trigger"`
	ExpectedCLI     *ExpectedCLI `json:"expected_cli"`
	UseJudge        bool         `json:"use_judge"`
	GradingCriteria *string      `json:"grading_criteria"`
}

// CLICall captures one shell/CLI invocation extracted from an execution trace.
type CLICall struct {
	Command       string `json:"command"`
	Stdin         string `json:"stdin,omitempty"`
	ExitCode      *int   `json:"exit_code,omitempty"`
	Stdout        string `json:"stdout,omitempty"`
	Stderr        string `json:"stderr,omitempty"`
	RestoredLines int    `json:"restored_lines,omitempty"`
}

// Trace is the normalized representation of one headless agent execution.
type Trace struct {
	ParseError     bool      `json:"parse_error,omitempty"`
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
	Passed         bool   `json:"passed"`
	Reason         string `json:"reason"`
	FailureType    string `json:"failure_type,omitempty"`
	CommandMatched bool   `json:"command_matched,omitempty"`
}

// JudgeResult captures the Layer-2 LLM-as-a-Judge outcome.
type JudgeResult struct {
	Status      string `json:"status"` // passed | failed | error | skipped
	Passed      bool   `json:"passed"`
	Verdict     string `json:"verdict,omitempty"` // PASS | FAIL
	Reasoning   string `json:"reasoning,omitempty"`
	Reason      string `json:"reason,omitempty"`
	FailureType string `json:"failure_type,omitempty"` // judge_fail | judge_error
	JudgeRunner string `json:"judge_runner,omitempty"`
	JudgeModel  string `json:"judge_model,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

// EvalResult mirrors one JSONL record written to a batch results.jsonl file.
type EvalResult struct {
	RepeatIndex     int          `json:"repeat_index"`
	Attempt         int          `json:"attempt"`
	ExecutionReason string       `json:"execution_reason"`
	TracePath       string       `json:"trace_path"`
	TraceSHA256     string       `json:"trace_sha256"`
	FailureType     string       `json:"failure_type,omitempty"`
	Status          string       `json:"status"`
	ID              string       `json:"id"`
	Category        string       `json:"category"`
	Input           string       `json:"input"`
	ShouldTrigger   bool         `json:"should_trigger"`
	ExpectedCLI     *ExpectedCLI `json:"expected_cli"`
	UseJudge        bool         `json:"use_judge"`
	GradingCriteria *string      `json:"grading_criteria,omitempty"`
	Passed          bool         `json:"passed"`
	FailureReasons  []string     `json:"failure_reasons"`
	TriggerCheck    CheckResult  `json:"trigger_check"`
	CLICheck        CheckResult  `json:"cli_check"`
	JudgeCheck      *JudgeResult `json:"judge_check,omitempty"`
	SkillLoaded     bool         `json:"skill_loaded"`
	SkillEvidence   []string     `json:"skill_evidence,omitempty"`
	CLICalls        []CLICall    `json:"cli_calls"`
	ToolOutput      string       `json:"tool_output,omitempty"`
	FinalAnswer     string       `json:"final_answer,omitempty"`
	Runner          string       `json:"runner"`
	RunnerExitCode  int          `json:"runner_exit_code"`
	DurationMs      int64        `json:"duration_ms"`
}
