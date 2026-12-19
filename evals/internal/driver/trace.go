package driver

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Each parser tracks one stream. Tool results may arrive in a later event.
type traceParser struct {
	trace                Trace
	calls                map[string]toolRef
	skillName, skillPath string
	lastText             string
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
	index    int
	evidence string
}

func (p *traceParser) processJSONEvent(evt map[string]any) {
	evtType := strings.ToLower(getString(evt, "type"))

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
