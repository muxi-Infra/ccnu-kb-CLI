package driver

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Each parser tracks one stream. Tool results may arrive in a later event.
type traceParser struct {
	trace                Trace
	calls                map[string]toolRef
	skillName, skillPath string
	lastText             string
	agyText              strings.Builder
	agyTextStep          int
}

// ParseTrace extracts normalized skill-loading evidence, CLI calls with exit codes,
// and final output from raw stdout/stderr logs (supporting JSONL streams and plain logs).
func ParseTrace(runner, stdout, stderr, skillName, skillPath string) Trace {
	raw := stdout
	if stderr != "" {
		if raw != "" && !strings.HasSuffix(raw, "\n") {
			raw += "\n"
		}
		raw += stderr
	}

	p := traceParser{
		trace: Trace{Runner: runner, CLICalls: []CLICall{}, RawTrace: raw},
		calls: make(map[string]toolRef), skillName: skillName, skillPath: skillPath,
		agyTextStep: -1,
	}
	parsedAnyJSON := false

	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var evt map[string]any
		if err := json.Unmarshal([]byte(trimmed), &evt); err != nil {
			p.trace.ParseError = true
			p.trace.RunnerError = "invalid JSON event"
			continue
		}
		parsedAnyJSON = true
		p.processJSONEvent(evt)
	}

	for _, ref := range p.calls {
		if ref.evidence != "" {
			p.trace.SkillLoaded = true
			p.trace.SkillEvidence = appendUnique(p.trace.SkillEvidence, ref.evidence)
		}
	}
	p.trace.detectSkillReads(skillName, skillPath)
	if !parsedAnyJSON && (runner == "codex" || runner == "agy" || runner == "claude") {
		p.trace.ParseError = true
		p.trace.RunnerError = "missing structured runner output"
	} else if !parsedAnyJSON && strings.TrimSpace(stdout) != "" {
		// Fallback for unstructured custom text logs.
		p.parsePlainTextFallback(stdout)
	}

	p.trace.FinalOutput = strings.TrimSpace(p.lastText)
	if p.trace.FinalOutput == "" && !parsedAnyJSON {
		p.trace.FinalOutput = strings.TrimSpace(stdout)
	}
	return p.trace
}

func (tr *Trace) detectSkillReads(skillName, skillPath string) {
	for _, call := range tr.CLICalls {
		if call.ExitCode != nil && *call.ExitCode == 0 && commandReadsSkill(call.Command, skillName, skillPath) {
			tr.SkillLoaded = true
			tr.SkillEvidence = appendUnique(tr.SkillEvidence, "command_read_skill:"+call.Command)
		}
	}
}

type toolRef struct {
	index     int
	evidence  string
	toolName  string
	hasOutput bool
}

func (p *traceParser) processJSONEvent(evt map[string]any) {
	evtType := strings.ToLower(getString(evt, "type"))
	if evtType == "" {
		if agyEvent := strings.ToLower(getString(evt, "event")); agyEvent != "" {
			p.processAgyEvent(agyEvent, evt)
			return
		}
	}

	// 1. Direct skill activation events (some CLIs emit explicit skill events).
	if evtType == "turn.failed" || evtType == "error" || (evtType == "result" && evt["is_error"] == true) {
		p.trace.RunnerError = "runner reported " + evtType
	}
	if (evtType == "skill_loaded" || evtType == "skill_activated" || evtType == "skill.loaded" || evtType == "skill") && evt["is_error"] != true {
		if matchesSkillRef(evt, p.skillName, p.skillPath) {
			p.trace.SkillLoaded = true
			p.trace.SkillEvidence = appendUnique(p.trace.SkillEvidence, "event:"+evtType)
		}
	}

	// 2. Codex JSONL events: {"type":"item.completed","item":{...}}
	if item, ok := evt["item"].(map[string]any); ok {
		itemType := strings.ToLower(getString(item, "type"))
		switch itemType {
		case "command_execution":
			if evtType == "" || evtType == "item.completed" {
				cmdStr := getString(item, "command")
				if cmdStr != "" {
					call := CLICall{
						Command: cmdStr,
						Stdout:  getString(item, "aggregated_output"),
					}
					if code, ok := getInt(item, "exit_code"); ok {
						call.ExitCode = &code
					}
					p.trace.CLICalls = append(p.trace.CLICalls, call)
				}
			}
		case "agent_message":
			if txt := getString(item, "text"); txt != "" {
				p.lastText = txt
			}
		case "file_read", "tool_call", "function_call":
			p.inspectToolUse(item)
		}
	}

	// 3. Claude / Agy stream-json: top-level result text.
	if evtType == "result" {
		if res := getString(evt, "result"); res != "" {
			p.lastText = res
		}
		if txt := getString(evt, "text"); txt != "" {
			p.lastText = txt
		}
	}

	// 4. Direct tool_use / tool_call / function_call events.
	if evtType == "tool_use" || evtType == "tool_call" || evtType == "function_call" {
		p.inspectToolUse(evt)
	}
	if evtType == "tool_result" || evtType == "tool_response" || evtType == "function_response" {
		p.inspectToolResult(evt)
	}

	// 5. Message envelopes: {"message":{"role":"assistant","content":[...]}}
	if msg, ok := evt["message"].(map[string]any); ok {
		p.inspectMessageObject(msg)
	}
	// Also handle top-level content arrays (e.g. {"role":"assistant","content":[...]}).
	if _, hasContent := evt["content"]; hasContent {
		p.inspectMessageObject(evt)
	}
}

func (p *traceParser) inspectMessageObject(msg map[string]any) {
	role := strings.ToLower(getString(msg, "role"))
	switch content := msg["content"].(type) {
	case string:
		if (role == "assistant" || role == "model") && strings.TrimSpace(content) != "" {
			p.lastText = content
		}
	case []any:
		var textParts []string
		for _, rawBlock := range content {
			block, ok := rawBlock.(map[string]any)
			if !ok {
				continue
			}
			bType := strings.ToLower(getString(block, "type"))
			switch bType {
			case "text":
				if t := getString(block, "text"); t != "" {
					textParts = append(textParts, t)
				}
			case "tool_use", "tool_call", "function_call":
				p.inspectToolUse(block)
			case "tool_result", "tool_response", "function_response":
				p.inspectToolResult(block)
			}
		}
		if (role == "assistant" || role == "model" || role == "") && len(textParts) > 0 {
			p.lastText = strings.Join(textParts, "\n")
		}
	}
}

func (p *traceParser) inspectToolUse(obj map[string]any) {
	name := strings.ToLower(firstNonEmpty(
		getString(obj, "name"),
		getString(obj, "tool"),
		getString(obj, "tool_name"),
	))
	callID := firstNonEmpty(
		getString(obj, "id"),
		getString(obj, "call_id"),
		getString(obj, "tool_use_id"),
	)

	inputMap := extractInputMap(obj)
	recordSkill := func(evidence string) {
		if obj["is_error"] == true {
			return
		}
		if code, ok := getInt(obj, "exit_code"); ok && code != 0 {
			return
		}
		if callID != "" {
			p.calls[callID] = toolRef{index: -1, evidence: evidence}
			return
		}
		p.trace.SkillLoaded = true
		p.trace.SkillEvidence = appendUnique(p.trace.SkillEvidence, evidence)
	}

	// Skill loader tools (Claude `Skill`, custom `load_skill`, `use_skill`, etc.)
	if isSkillToolName(name) {
		if matchesSkillRef(inputMap, p.skillName, p.skillPath) || matchesSkillRef(obj, p.skillName, p.skillPath) {
			recordSkill("tool:" + name)
		}
		return
	}

	// File reading tools (`read_file`, `Read`, `view_file`, `open_file`)
	if isFileReadToolName(name) {
		path := firstNonEmpty(
			getString(inputMap, "Path"),
			getString(inputMap, "path"),
			getString(inputMap, "AbsolutePath"),
			getString(inputMap, "absolute_path"),
			getString(inputMap, "file_path"),
			getString(inputMap, "filepath"),
			getString(inputMap, "target_file"),
		)
		if pathMatchesSkill(path, p.skillName, p.skillPath) {
			recordSkill("read_file:" + path)
		}
		return
	}

	// Shell/command execution tools (`run_command`, `Bash`, `shell`, `exec_command`, `terminal`)
	if isShellToolName(name) {
		cmdStr := firstNonEmpty(
			getString(inputMap, "CommandLine"),
			getString(inputMap, "command"),
			getString(inputMap, "cmd"),
			getString(inputMap, "script"),
		)
		if cmdStr != "" {
			call := CLICall{Command: cmdStr}
			if code, ok := getInt(obj, "exit_code"); ok {
				call.ExitCode = &code
			}
			p.trace.CLICalls = append(p.trace.CLICalls, call)
			if callID != "" {
				p.calls[callID] = toolRef{index: len(p.trace.CLICalls) - 1}
			}
		}
	}
}

func (p *traceParser) inspectToolResult(obj map[string]any) {
	callID := firstNonEmpty(
		getString(obj, "tool_use_id"),
		getString(obj, "call_id"),
		getString(obj, "id"),
	)
	ref, ok := p.calls[callID]
	if !ok {
		return
	}
	content := extractToolResultContent(obj)
	code, known := getInt(obj, "exit_code")
	if res, ok := obj["result"].(map[string]any); ok && !known {
		code, known = getInt(res, "exit_code")
	}
	if !known {
		code, known = parseExitCodeFromText(content)
	}
	if isErr, ok := obj["is_error"].(bool); ok {
		if isErr && code == 0 {
			code = 1
		}
		known = true
	}
	if ref.evidence != "" {
		if known && code != 0 {
			delete(p.calls, callID)
		}
		return
	}
	target := &p.trace.CLICalls[ref.index]
	if target.Stdout == "" {
		target.Stdout = content
	}
	if known {
		target.ExitCode = &code
	}
}

func (p *traceParser) processAgyEvent(agyEvent string, evt map[string]any) {
	switch agyEvent {
	case "init":
		return
	case "step_update":
		step, ok := evt["step_update"].(map[string]any)
		if !ok {
			return
		}
		p.processAgyStepUpdate(step)
	case "result":
		resObj, ok := evt["result"].(map[string]any)
		if !ok {
			resObj = evt
		}
		p.processAgyResult(resObj)
	case "error":
		msg := firstNonEmpty(anyToString(evt["error"]), getString(evt, "message"))
		if strings.TrimSpace(msg) != "" {
			p.trace.RunnerError = "runner error: " + strings.TrimSpace(msg)
		} else if p.trace.RunnerError == "" {
			p.trace.RunnerError = "runner reported error"
		}
	}
}

func (p *traceParser) processAgyStepUpdate(step map[string]any) {
	stepType := strings.ToLower(getString(step, "step_type"))
	state := strings.ToUpper(strings.TrimSpace(getString(step, "state")))
	stepIdx, hasStepIdx := getInt(step, "step_index")

	switch stepType {
	case "agent_response":
		if delta := getString(step, "text_delta"); delta != "" {
			if hasStepIdx && stepIdx != p.agyTextStep {
				p.agyText.Reset()
				p.agyTextStep = stepIdx
			}
			p.agyText.WriteString(delta)
			p.lastText = p.agyText.String()
		} else if txt := getString(step, "text"); txt != "" {
			p.lastText = txt
		}
	case "tool":
		toolInfo, _ := step["tool_info"].(map[string]any)
		if toolInfo == nil {
			toolInfo = map[string]any{}
		}
		name := strings.ToLower(firstNonEmpty(
			getString(toolInfo, "name"),
			getString(step, "tool_name"),
		))
		callID := firstNonEmpty(
			getString(toolInfo, "id"),
			getString(toolInfo, "call_id"),
			getString(toolInfo, "tool_use_id"),
			getString(step, "call_id"),
		)
		if callID == "" && hasStepIdx {
			callID = fmt.Sprintf("agy-step-%d", stepIdx)
		}

		inputMap := extractInputMap(toolInfo)
		errMap, hasErrObj := toolInfo["error"].(map[string]any)
		errStr := ""
		if hasErrObj {
			errStr = firstNonEmpty(getString(errMap, "message"), getString(errMap, "error"))
		} else if s := getString(toolInfo, "error"); s != "" {
			errStr = s
		}
		isError := hasErrObj || errStr != "" || state == "ERROR" || state == "FAILED" || state == "CANCELLED" || state == "DENIED"
		output := extractToolResultContent(toolInfo)

		if isSkillToolName(name) || isFileReadToolName(name) {
			if isError {
				if callID != "" {
					delete(p.calls, callID)
				}
				return
			}
			if state != "DONE" && state != "" {
				return
			}
			evidence := ""
			if isSkillToolName(name) {
				if matchesSkillRef(inputMap, p.skillName, p.skillPath) || matchesSkillRef(toolInfo, p.skillName, p.skillPath) {
					evidence = "tool:" + name
				}
			} else {
				path := firstNonEmpty(
					getString(inputMap, "Path"),
					getString(inputMap, "path"),
					getString(inputMap, "AbsolutePath"),
					getString(inputMap, "absolute_path"),
					getString(inputMap, "file_path"),
					getString(inputMap, "filepath"),
					getString(inputMap, "target_file"),
				)
				if pathMatchesSkill(path, p.skillName, p.skillPath) {
					evidence = "read_file:" + path
				}
			}
			if evidence == "" {
				return
			}
			if callID != "" {
				p.calls[callID] = toolRef{index: -1, evidence: evidence, toolName: name, hasOutput: output != ""}
			} else {
				p.trace.SkillLoaded = true
				p.trace.SkillEvidence = appendUnique(p.trace.SkillEvidence, evidence)
			}
			return
		}

		if isShellToolName(name) {
			cmdStr := firstNonEmpty(
				getString(inputMap, "CommandLine"),
				getString(inputMap, "command"),
				getString(inputMap, "cmd"),
				getString(inputMap, "script"),
			)
			var target *CLICall
			if callID != "" {
				if ref, exists := p.calls[callID]; exists && ref.index >= 0 {
					target = &p.trace.CLICalls[ref.index]
				}
			}
			if target == nil {
				if cmdStr == "" {
					return
				}
				p.trace.CLICalls = append(p.trace.CLICalls, CLICall{Command: cmdStr})
				idx := len(p.trace.CLICalls) - 1
				if callID != "" {
					p.calls[callID] = toolRef{index: idx, toolName: name}
				}
				target = &p.trace.CLICalls[idx]
			} else if target.Command == "" && cmdStr != "" {
				target.Command = cmdStr
			}
			if output != "" && target.Stdout == "" {
				target.Stdout = output
			}
			if errStr != "" && target.Stderr == "" {
				target.Stderr = errStr
			}
			code, known := getInt(toolInfo, "exit_code")
			if !known {
				code, known = getInt(step, "exit_code")
			}
			if !known && output != "" {
				code, known = parseExitCodeFromText(output)
			}
			if !known && isError {
				code, known = 1, true
			}
			if known {
				target.ExitCode = &code
			}
		}
	}
}

func (p *traceParser) processAgyResult(resObj map[string]any) {
	response := firstNonEmpty(
		getString(resObj, "response"),
		getString(resObj, "result"),
		getString(resObj, "text"),
	)
	if strings.TrimSpace(response) != "" {
		p.lastText = response
	}
	status := strings.ToUpper(strings.TrimSpace(getString(resObj, "status")))
	if status != "" && status != "SUCCESS" && status != "OK" && status != "COMPLETED" && p.trace.RunnerError == "" {
		p.trace.RunnerError = "runner reported " + strings.ToLower(status)
	}
	if errVal, ok := resObj["error"]; ok && errVal != nil {
		if msg := strings.TrimSpace(anyToString(errVal)); msg != "" {
			p.trace.RunnerError = "runner error: " + msg
		}
	}
	if deniedRaw, ok := resObj["denied_actions"].([]any); ok && len(deniedRaw) > 0 {
		var actions []string
		deniedRead := false
		for _, item := range deniedRaw {
			action := ""
			if m, ok := item.(map[string]any); ok {
				action = firstNonEmpty(getString(m, "action"), getString(m, "display_name"))
			} else {
				action = strings.TrimSpace(anyToString(item))
			}
			if action != "" {
				actions = appendUnique(actions, action)
				if isFileReadToolName(strings.ToLower(action)) || strings.EqualFold(action, "readfile") {
					deniedRead = true
				}
			}
		}
		if deniedRead {
			for id, ref := range p.calls {
				if ref.evidence != "" && isFileReadToolName(ref.toolName) && !ref.hasOutput {
					delete(p.calls, id)
				}
			}
		}
		if len(actions) > 0 && strings.TrimSpace(response) == "" && p.trace.RunnerError == "" {
			p.trace.RunnerError = fmt.Sprintf("agy headless permission denied (%s); re-run with --agy-skip-permissions or configure permissions.allow", strings.Join(actions, ", "))
		}
	}
}

func (p *traceParser) parsePlainTextFallback(text string) {
	// Only explicit command records count. A prose mention is not an execution.
	cmdLineRx := regexp.MustCompile(`(?m)^(?:\$\s*|COMMAND:\s*)([^\r\n]+)`)
	for _, match := range cmdLineRx.FindAllStringSubmatch(text, -1) {
		cmdStr := strings.TrimSpace(match[1])
		call := CLICall{Command: cmdStr}
		if code, ok := parseExitCodeFromText(cmdStr); ok {
			call.ExitCode = &code
			if code == 0 && commandReadsSkill(cmdStr, p.skillName, p.skillPath) {
				p.trace.SkillLoaded = true
				p.trace.SkillEvidence = appendUnique(p.trace.SkillEvidence, "text:"+cmdStr)
			}
		}
		p.trace.CLICalls = append(p.trace.CLICalls, call)
	}
}
