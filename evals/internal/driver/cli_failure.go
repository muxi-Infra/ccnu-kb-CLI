package driver

import (
	"encoding/json"
	"slices"
	"strings"

	"ccnu-kb-cli/cmd"
	"ccnu-kb-cli/internal/output"
)

// commandFailureForExpected evaluates command exit status and structured error
// envelopes while honoring optional ExpectedCLI.AllowExitCodes (e.g. partial
// 404 exit codes 4/5 on batch record, or unready report exit code 3 on ready).
func commandFailureForExpected(call CLICall, exp *ExpectedCLI) string {
	var allow []int
	if exp != nil {
		allow = exp.AllowExitCodes
	}
	if len(allow) > 0 && call.ExitCode != nil && slices.Contains(allow, *call.ExitCode) {
		kind := structuredFailure(call)
		switch kind {
		case "", "cli_nonzero_exit":
			return ""
		case "service_unavailable":
			if *call.ExitCode == cmd.ExitUnavailable && exp != nil && exp.Subcommand == "ready" && hasReadyReportEnvelope(call) {
				return ""
			}
			return kind
		default:
			return kind
		}
	}
	return commandFailure(call)
}

func hasReadyReportEnvelope(call CLICall) bool {
	checkLine := func(raw string) bool {
		var env struct {
			OK      *bool               `json:"ok"`
			Command string              `json:"command"`
			Error   output.ErrorPayload `json:"error"`
			Data    struct {
				Checks map[string]json.RawMessage `json:"checks"`
			} `json:"data"`
		}
		if raw == "" || json.Unmarshal([]byte(raw), &env) != nil || env.OK == nil {
			return false
		}
		return env.Command == "ready" && env.Error.Type == "" && len(env.Data.Checks) > 0
	}
	if checkLine(strings.TrimSpace(call.Stdout)) {
		return true
	}
	for line := range strings.SplitSeq(call.Stdout, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "{") && checkLine(trimmed) {
			return true
		}
	}
	return false
}

// Read only structured CLI errors. Free text (including search hits) can
// mention error names without indicating an actual service failure.
func commandFailure(call CLICall) string {
	if kind := structuredFailure(call); kind != "" {
		return kind
	}
	if call.ExitCode == nil {
		return "cli_nonzero_exit"
	}
	switch *call.ExitCode {
	case cmd.ExitOK:
		return ""
	case cmd.ExitUnavailable:
		return "service_unavailable"
	case cmd.ExitValidation:
		return "cli_validation_error"
	default:
		return "cli_nonzero_exit"
	}
}

func structuredFailure(call CLICall) string {
	for _, stream := range []string{call.Stderr, call.Stdout} {
		if kind := envelopeFailure(stream); kind != "" {
			return kind
		}
		// Verbose and shell-wrapped calls can put diagnostics before the envelope.
		if !strings.Contains(stream, "\n") {
			continue
		}
		for line := range strings.SplitSeq(stream, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "{") {
				if kind := envelopeFailure(line); kind != "" {
					return kind
				}
			}
		}
	}
	return ""
}

func envelopeFailure(raw string) string {
	var env struct {
		OK      *bool               `json:"ok"`
		Command string              `json:"command"`
		Error   output.ErrorPayload `json:"error"`
		Data    struct {
			Results []struct {
				Error *output.ErrorPayload `json:"error"`
			} `json:"results"`
		} `json:"data"`
	}
	if raw == "" || json.Unmarshal([]byte(raw), &env) != nil || env.OK == nil || *env.OK {
		return ""
	}
	if env.Command == "ready" && env.Error.Type == "" {
		return "service_unavailable"
	}
	if kind := payloadFailure(env.Error); kind != "" {
		return kind
	}
	for _, item := range env.Data.Results {
		if item.Error != nil {
			if kind := payloadFailure(*item.Error); kind != "" {
				return kind
			}
		}
	}
	return "cli_nonzero_exit"
}

func payloadFailure(p output.ErrorPayload) string {
	for _, v := range []string{p.Type, p.Code} {
		switch v {
		case "network_error":
			return "network_error"
		case "dependency_unavailable", "service_unavailable":
			return "service_unavailable"
		case "validation_error", "invalid_cursor":
			return "cli_validation_error"
		}
	}
	if p.HTTPStatus >= 500 {
		return "service_unavailable"
	}
	return ""
}
