package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"ccnu-kb-cli/internal/client"
)

// parsedKBCommand holds a structured, order-independent parse of one kbctl command.
type parsedKBCommand struct {
	Subcommand    string
	Positionals   []string
	Flags         map[string][]string
	BoolFlags     map[string]bool
	FlagsSet      map[string]bool
	HasStdin      bool
	StdinContent  string
	SearchJSON    *client.SearchRequest
	SearchJSONErr error
}

// kbctl flag metadata matching cmd/root.go, cmd/search.go, cmd/record.go, cmd/health.go.
var (
	kbBoolFlags = map[string]bool{
		"pretty":    true,
		"verbose":   true,
		"stdin":     true,
		"meta-only": true,
		"help":      true,
	}
	kbSliceFlags = map[string]bool{
		"all":      true,
		"any":      true,
		"exclude":  true,
		"phrase":   true,
		"pool":     true,
		"doc-type": true,
		"audience": true,
	}
	kbValueFlags = map[string]bool{
		"base-url":      true,
		"timeout":       true,
		"format":        true,
		"request-id":    true,
		"query":         true,
		"all":           true,
		"any":           true,
		"exclude":       true,
		"phrase":        true,
		"pool":          true,
		"doc-type":      true,
		"audience":      true,
		"authority-min": true,
		"page-size":     true,
		"cursor":        true,
		"input-json":    true,
		"max-chars":     true,
		"offset-chars":  true,
		"concurrency":   true,
	}
	kbShortAliases = map[string]string{
		"q": "query",
		"h": "help",
	}
)

func canonicalFlagName(name string) string {
	name = strings.TrimSpace(strings.TrimLeft(name, "-"))
	name = strings.ToLower(name)
	if alias, ok := kbShortAliases[name]; ok {
		return alias
	}
	return name
}

// tokenizeCommand splits a single command invocation into shell-like tokens
// (supporting single quotes, PowerShell ” single-quote escapes, double quotes,
// and backslash escapes inside double quotes).
func tokenizeCommand(s string) ([]string, error) {
	var tokens []string
	var buf strings.Builder
	var quote rune
	inToken := false
	runes := []rune(strings.TrimSpace(s))

	flush := func() {
		if inToken {
			tokens = append(tokens, buf.String())
			buf.Reset()
			inToken = false
		}
	}

	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != 0 {
			if quote == '\'' {
				if r == '\'' {
					// PowerShell doubled single-quote escape inside single-quoted string.
					if i+1 < len(runes) && runes[i+1] == '\'' {
						buf.WriteRune('\'')
						i++
						continue
					}
					quote = 0
					continue
				}
				buf.WriteRune(r)
				continue
			}
			// Double-quoted string
			if r == '\\' && i+1 < len(runes) {
				next := runes[i+1]
				if next == '"' || next == '\\' {
					buf.WriteRune(next)
					i++
					continue
				}
			}
			// PowerShell backtick escape inside double-quoted string (e.g. `" or ``).
			if r == '`' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '`') {
				buf.WriteRune(runes[i+1])
				i++
				continue
			}
			if r == '"' {
				quote = 0
				continue
			}
			buf.WriteRune(r)
			continue
		}

		switch {
		case unicode.IsSpace(r):
			flush()
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		default:
			buf.WriteRune(r)
			inToken = true
		}
	}
	flush()
	if quote != 0 {
		return nil, errors.New("unclosed quote in command")
	}
	return tokens, nil
}

// parseKBCommand parses a normalized kbctl command segment (e.g. "kbctl search ...")
// along with optional stdin or upstream piped shell segments.
func parseKBCommand(kbSegment string, callStdin string, upstreamParts []string, piped bool) (*parsedKBCommand, error) {
	tokens, err := tokenizeCommand(kbSegment)
	if err != nil {
		return nil, err
	}
	if len(tokens) < 2 {
		return nil, errors.New("missing kbctl subcommand")
	}
	exe := strings.ToLower(strings.ReplaceAll(tokens[0], "\\", "/"))
	switch exe {
	case "kbctl", "kbctl.exe", "./kbctl", "./kbctl.exe":
	default:
		if !strings.HasSuffix(exe, "/kbctl") && !strings.HasSuffix(exe, "/kbctl.exe") {
			return nil, fmt.Errorf("not a kbctl command: %q", tokens[0])
		}
	}

	p := &parsedKBCommand{
		Flags:     make(map[string][]string),
		BoolFlags: make(map[string]bool),
		FlagsSet:  make(map[string]bool),
	}

	args := tokens[1:]
	positionalOnly := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !positionalOnly && tok == "--" {
			positionalOnly = true
			continue
		}
		if !positionalOnly && strings.HasPrefix(tok, "-") && tok != "-" {
			namePart := tok
			valPart := ""
			hasEq := false
			// Handle attached short value flags (pflag style: -q转专业 or -q=转专业).
			if !strings.HasPrefix(tok, "--") {
				tokRunes := []rune(tok)
				if len(tokRunes) > 2 {
					short := strings.ToLower(string(tokRunes[1]))
					if alias, ok := kbShortAliases[short]; ok && kbValueFlags[alias] {
						namePart = "-" + short
						hasEq = true
						if tokRunes[2] == '=' {
							valPart = string(tokRunes[3:])
						} else {
							valPart = string(tokRunes[2:])
						}
					}
				}
			}
			if !hasEq {
				if eq := strings.IndexByte(tok, '='); eq > 0 {
					namePart = tok[:eq]
					valPart = tok[eq+1:]
					hasEq = true
				}
			}
			name := canonicalFlagName(namePart)
			if kbBoolFlags[name] {
				p.FlagsSet[name] = true
				if hasEq {
					b, err := strconv.ParseBool(strings.TrimSpace(valPart))
					if err != nil {
						return nil, fmt.Errorf("invalid bool flag %s=%q", namePart, valPart)
					}
					p.BoolFlags[name] = b
				} else {
					p.BoolFlags[name] = true
				}
				continue
			}
			if kbValueFlags[name] {
				if !hasEq {
					if i+1 >= len(args) {
						return nil, fmt.Errorf("flag %s missing value", namePart)
					}
					i++
					valPart = args[i]
				}
				p.FlagsSet[name] = true
				if kbSliceFlags[name] {
					for _, item := range strings.Split(valPart, ",") {
						if trimmed := strings.TrimSpace(item); trimmed != "" {
							p.Flags[name] = append(p.Flags[name], trimmed)
						}
					}
				} else {
					p.Flags[name] = append(p.Flags[name], valPart)
				}
				continue
			}
			// Unknown flag: treat as value flag only if '=' was used, otherwise ignore safely.
			p.FlagsSet[name] = true
			if hasEq {
				p.Flags[name] = append(p.Flags[name], valPart)
			}
			continue
		}
		if p.Subcommand == "" {
			p.Subcommand = strings.ToLower(tok)
		} else {
			p.Positionals = append(p.Positionals, tok)
		}
	}

	if p.Subcommand == "" {
		return nil, errors.New("missing kbctl subcommand")
	}

	// Resolve stdin payload if piped or provided via call.Stdin.
	stdinText := strings.TrimSpace(callStdin)
	if stdinText != "" {
		p.HasStdin = true
		p.StdinContent = stdinText
	} else if piped && len(upstreamParts) > 0 {
		p.HasStdin = true
		p.StdinContent = extractPipedPayload(upstreamParts)
	}

	// Parse SearchRequest JSON when --input-json or --stdin is used on `search`.
	if p.Subcommand == "search" {
		if p.FlagsSet["input-json"] {
			raw := lastFlagValue(p.Flags["input-json"])
			req, err := parseSearchRequestJSON(raw)
			p.SearchJSON, p.SearchJSONErr = req, err
		} else if p.BoolFlags["stdin"] {
			if !p.HasStdin {
				p.SearchJSONErr = errors.New("--stdin specified without piped input or stdin payload")
			} else {
				req, err := parseSearchRequestJSON(p.StdinContent)
				p.SearchJSON, p.SearchJSONErr = req, err
			}
		}
	}

	return p, nil
}

var (
	psHereStringRx = regexp.MustCompile(`(?s)@['"]\r?\n?(.*?)\r?\n?['"]@`)
	psArrayItemRx  = regexp.MustCompile(`['"]([^'"]+)['"]`)
)

// pipelineUpstreamSegments extracts only the segments belonging to the active
// pipe chain feeding parts[targetIdx] (plus any preceding segments if the pipe
// source is a $var reference or a semicolon-split PowerShell hashtable @{...}).
func pipelineUpstreamSegments(parts []string, piped []bool, targetIdx int) ([]string, bool) {
	if targetIdx <= 0 || targetIdx >= len(parts) || targetIdx >= len(piped) || !piped[targetIdx] {
		return nil, false
	}
	chainStart := targetIdx
	for chainStart > 0 && piped[chainStart] {
		chainStart--
	}
	// If the pipe starts with ConvertTo-Json preceded by a semicolon-split @{ ... },
	// extend back to the segment opening '@{'.
	if chainStart+1 < targetIdx && strings.Contains(strings.ToLower(parts[chainStart+1]), "convertto-json") {
		if strings.HasSuffix(strings.TrimSpace(parts[chainStart]), "}") && !strings.Contains(parts[chainStart], "@{") {
			for s := chainStart - 1; s >= 0; s-- {
				if strings.Contains(parts[s], "@{") {
					chainStart = s
					break
				}
				if piped[s+1] {
					continue
				}
			}
		}
	}
	// If the pipe head is a PowerShell variable ($body | kbctl ...), include earlier
	// segments so extractPipedPayload can resolve `$body = ...`.
	if strings.HasPrefix(strings.TrimSpace(parts[chainStart]), "$") && chainStart > 0 {
		return parts[:targetIdx], true
	}
	return parts[chainStart:targetIdx], true
}

// extractPipedPayload extracts the literal text piped into kbctl from upstream
// shell segments (PowerShell string literal, here-string, echo/printf/Write-Output,
// PowerShell array, or PowerShell hashtable piped to ConvertTo-Json).
func extractPipedPayload(upstreamParts []string) string {
	if len(upstreamParts) == 0 {
		return ""
	}
	prev := strings.TrimSpace(upstreamParts[len(upstreamParts)-1])
	// Handle PowerShell ConvertTo-Json pipeline: @{ ... } | ConvertTo-Json ... | kbctl search --stdin
	// Note: evalrun.Split splits on ';' outside quotes, so a single-line hashtable
	// @{ a = 1; b = 2 } spans multiple upstream segments ending with '}' and starting with '@{'.
	if strings.Contains(strings.ToLower(prev), "convertto-json") && len(upstreamParts) >= 2 {
		if joined, ok := reconstructPowerShellHashtable(upstreamParts[:len(upstreamParts)-1]); ok {
			if converted, ok := parsePowerShellHashtableJSON(joined); ok {
				return converted
			}
		}
		prev = strings.TrimSpace(upstreamParts[len(upstreamParts)-2])
	}

	if m := psHereStringRx.FindStringSubmatch(prev); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}

	// Strip common echo / printf / Write-Output prefix.
	lower := strings.ToLower(prev)
	for _, prefix := range []string{"write-output ", "echo ", "printf "} {
		if strings.HasPrefix(lower, prefix) {
			rest := strings.TrimSpace(prev[len(prefix):])
			// Strip optional flags like -n or -e on echo
			for strings.HasPrefix(rest, "-n ") || strings.HasPrefix(rest, "-e ") || strings.HasPrefix(rest, "-ne ") {
				_, rest, _ = strings.Cut(rest, " ")
				rest = strings.TrimSpace(rest)
			}
			prev = rest
			break
		}
	}

	// Handle PowerShell array literal like @('DOC-1','DOC-2','DOC-3')
	if strings.HasPrefix(prev, "@(") && strings.HasSuffix(prev, ")") {
		inner := prev[2 : len(prev)-1]
		matches := psArrayItemRx.FindAllStringSubmatch(inner, -1)
		if len(matches) > 0 {
			var lines []string
			for _, m := range matches {
				lines = append(lines, m[1])
			}
			return strings.Join(lines, "\n")
		}
	}

	// If prev is a quoted string (single or double), unquote it.
	if unquoted, ok := unquoteShellLiteral(prev); ok {
		return unquoted
	}

	// If prev references a PowerShell variable (e.g. $body | kbctl search --stdin),
	// look for an assignment in earlier segments: $body = '{...}'
	if strings.HasPrefix(prev, "$") && len(upstreamParts) >= 2 {
		varName := prev
		for i := len(upstreamParts) - 2; i >= 0; i-- {
			seg := strings.TrimSpace(upstreamParts[i])
			if strings.HasPrefix(strings.ToLower(seg), strings.ToLower(varName)) {
				if _, rhs, ok := strings.Cut(seg, "="); ok {
					rhs = strings.TrimSpace(rhs)
					if m := psHereStringRx.FindStringSubmatch(rhs); len(m) == 2 {
						return strings.TrimSpace(m[1])
					}
					if converted, ok := parsePowerShellHashtableJSON(rhs); ok {
						return converted
					}
					if unquoted, ok := unquoteShellLiteral(rhs); ok {
						return unquoted
					}
					return rhs
				}
			}
		}
	}

	return prev
}

func unquoteShellLiteral(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 2 {
		return "", false
	}
	if s[0] == '\'' && s[len(s)-1] == '\'' {
		inner := s[1 : len(s)-1]
		inner = strings.ReplaceAll(inner, "''", "'")
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		return inner, true
	}
	if s[0] == '"' && s[len(s)-1] == '"' {
		inner := s[1 : len(s)-1]
		inner = strings.ReplaceAll(inner, "`\"", `"`)
		inner = strings.ReplaceAll(inner, "`n", "\n")
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		inner = strings.ReplaceAll(inner, `\n`, "\n")
		return inner, true
	}
	return "", false
}

func reconstructPowerShellHashtable(parts []string) (string, bool) {
	if len(parts) == 0 {
		return "", false
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	if !strings.HasSuffix(last, "}") {
		return "", false
	}
	for start := len(parts) - 1; start >= 0; start-- {
		candidate := strings.TrimSpace(strings.Join(parts[start:], "; "))
		if idx := strings.Index(candidate, "@{"); idx >= 0 {
			return strings.TrimSpace(candidate[idx:]), true
		}
	}
	return "", false
}

// parsePowerShellHashtableJSON makes a best-effort conversion of simple PowerShell
// hashtables like @{ q = "转专业"; pools = @("core","publicity"); page_size = 5 }
// into JSON so ConvertTo-Json pipelines can also be structurally validated.
func parsePowerShellHashtableJSON(src string) (string, bool) {
	s := strings.TrimSpace(src)
	if !strings.HasPrefix(s, "@{") || !strings.HasSuffix(s, "}") {
		return "", false
	}
	inner := strings.TrimSpace(s[2 : len(s)-1])
	obj := make(map[string]any)
	parts := splitTopLevel(inner, ';', '\n')
	for _, entry := range parts {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			return "", false
		}
		key := strings.Trim(strings.TrimSpace(k), `"'`)
		valStr := strings.TrimSpace(v)
		if key == "" {
			return "", false
		}
		if strings.HasPrefix(valStr, "@(") && strings.HasSuffix(valStr, ")") {
			var arr []string
			for _, item := range splitTopLevel(valStr[2:len(valStr)-1], ',') {
				item = strings.TrimSpace(item)
				if u, ok := unquoteShellLiteral(item); ok {
					arr = append(arr, u)
				} else if item != "" {
					arr = append(arr, item)
				}
			}
			obj[key] = arr
		} else if n, err := strconv.Atoi(valStr); err == nil {
			obj[key] = n
		} else if b, err := strconv.ParseBool(strings.TrimPrefix(valStr, "$")); err == nil {
			obj[key] = b
		} else if u, ok := unquoteShellLiteral(valStr); ok {
			obj[key] = u
		} else if strings.HasPrefix(valStr, "@{") {
			if subJSON, ok := parsePowerShellHashtableJSON(valStr); ok {
				var subObj map[string]any
				if json.Unmarshal([]byte(subJSON), &subObj) == nil {
					obj[key] = subObj
				}
			}
		} else {
			obj[key] = valStr
		}
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func splitTopLevel(s string, seps ...byte) []string {
	var out []string
	var quote byte
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' {
				if c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
					continue
				}
				if c == '`' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '`') {
					i++
					continue
				}
			} else if quote == '\'' {
				if c == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && slices.Contains(seps, c) {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func parseSearchRequestJSON(raw string) (*client.SearchRequest, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty JSON payload")
	}
	// Try direct unmarshal first.
	var req client.SearchRequest
	if err := json.Unmarshal([]byte(s), &req); err == nil {
		return &req, nil
	}
	// If wrapped in extra PowerShell escaping (e.g. `\"` left over), unescape once and retry.
	if strings.Contains(s, `\"`) {
		unescaped := strings.ReplaceAll(s, `\"`, `"`)
		if err := json.Unmarshal([]byte(unescaped), &req); err == nil {
			return &req, nil
		}
	}
	// Try extracting the outermost JSON object `{...}`.
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			candidate := s[start : end+1]
			if err := json.Unmarshal([]byte(candidate), &req); err == nil {
				return &req, nil
			}
		}
	}
	return nil, fmt.Errorf("invalid SearchRequest JSON: %s", truncateStr(s, 120))
}

func lastFlagValue(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[len(vals)-1]
}

// matchExpectedCLI validates one parsed kbctl command against ExpectedCLI.
func matchExpectedCLI(exp *ExpectedCLI, p *parsedKBCommand) (bool, string) {
	if exp == nil {
		return false, "no expected_cli configured"
	}
	if p.Subcommand != exp.Subcommand {
		return false, fmt.Sprintf("subcommand mismatch: got %q, want %q", p.Subcommand, exp.Subcommand)
	}

	// 1. Validate input modes (e.g. hp-06 requiring --input-json or --stdin).
	if len(exp.InputModesAnyOf) > 0 {
		modeMatched := false
		for _, mode := range exp.InputModesAnyOf {
			switch mode {
			case "input-json":
				if p.FlagsSet["input-json"] {
					modeMatched = true
				}
			case "stdin":
				if p.BoolFlags["stdin"] && p.HasStdin {
					modeMatched = true
				}
			}
		}
		if !modeMatched {
			return false, fmt.Sprintf("expected input mode in %v (with piped/stdin payload for --stdin)", exp.InputModesAnyOf)
		}
	}

	// 2. Validate JSON body if specified.
	if exp.JSONBody != nil {
		if p.SearchJSONErr != nil {
			return false, fmt.Sprintf("json_body parse failed: %v", p.SearchJSONErr)
		}
		if p.SearchJSON == nil {
			return false, "expected JSON search request body via --input-json or --stdin"
		}
		if ok, reason := matchExpectedJSONBody(exp.JSONBody, p.SearchJSON); !ok {
			return false, reason
		}
	}

	// 3. Validate query_any_of across positional query, -q/--query, --all/--any/--phrase, or JSON body.
	if len(exp.QueryAnyOf) > 0 {
		if !matchesQueryAnyOf(p, exp.QueryAnyOf) {
			return false, fmt.Sprintf("query/keywords missing any of %v", exp.QueryAnyOf)
		}
	}

	// 4. Validate args_contains (for `record`, checks positional args AND piped/stdin IDs when --stdin is set).
	if len(exp.ArgsContains) > 0 {
		if p.Subcommand == "record" && p.BoolFlags["stdin"] && !p.HasStdin {
			return false, "record --stdin specified without piped or stdin doc IDs"
		}
		argPool := collectRecordArgs(p)
		for _, want := range exp.ArgsContains {
			if !containsToken(argPool, want) {
				return false, fmt.Sprintf("missing required argument %q", want)
			}
		}
	}

	// 5. Validate structured flags (order-independent, handles aliases, slices, ints, ranges, bools, and SearchRequest JSON equivalents).
	for rawName, wantVal := range exp.Flags {
		name := canonicalFlagName(rawName)
		if ok, reason := matchExpectedFlag(p, name, wantVal); !ok {
			return false, reason
		}
	}

	return true, ""
}

func matchExpectedJSONBody(spec *ExpectedJSONSpec, req *client.SearchRequest) (bool, string) {
	if len(spec.QueryAnyOf) > 0 {
		if !searchRequestContainsAny(req, spec.QueryAnyOf) {
			return false, fmt.Sprintf("json_body query/keywords missing any of %v", spec.QueryAnyOf)
		}
	}
	pools := req.Pools
	if len(pools) == 0 {
		pools = []string{"core"}
	}
	for _, want := range spec.PoolsAll {
		if !slices.Contains(pools, want) {
			return false, fmt.Sprintf("json_body.pools missing %q (got %v)", want, pools)
		}
	}
	for _, want := range spec.DocTypesAll {
		if !slices.Contains(req.DocTypes, want) {
			return false, fmt.Sprintf("json_body.doc_types missing %q (got %v)", want, req.DocTypes)
		}
	}
	for _, want := range spec.AudiencesAll {
		if !slices.Contains(req.Audiences, want) {
			return false, fmt.Sprintf("json_body.audiences missing %q (got %v)", want, req.Audiences)
		}
	}
	if spec.AuthorityMin != nil {
		if req.AuthorityMin == nil || *req.AuthorityMin != *spec.AuthorityMin {
			return false, fmt.Sprintf("json_body.authority_min mismatch (want %d)", *spec.AuthorityMin)
		}
	}
	if spec.PageSize != nil {
		if req.PageSize != *spec.PageSize {
			return false, fmt.Sprintf("json_body.page_size mismatch: got %d, want %d", req.PageSize, *spec.PageSize)
		}
	}
	if spec.PageSizeRange != nil {
		ps := req.PageSize
		if ps == 0 {
			ps = 10
		}
		if !inIntRange(ps, spec.PageSizeRange) {
			return false, fmt.Sprintf("json_body.page_size=%d out of expected range", ps)
		}
	}
	return true, ""
}

func matchesQueryAnyOf(p *parsedKBCommand, terms []string) bool {
	if p.SearchJSON != nil {
		if searchRequestContainsAny(p.SearchJSON, terms) {
			return true
		}
	}
	var texts []string
	texts = append(texts, p.Positionals...)
	texts = append(texts, p.Flags["query"]...)
	texts = append(texts, p.Flags["all"]...)
	texts = append(texts, p.Flags["any"]...)
	texts = append(texts, p.Flags["phrase"]...)
	joined := strings.ToLower(strings.Join(texts, " "))
	for _, term := range terms {
		if strings.Contains(joined, strings.ToLower(term)) {
			return true
		}
	}
	return false
}

func searchRequestContainsAny(req *client.SearchRequest, terms []string) bool {
	var texts []string
	if req.Q != nil {
		texts = append(texts, *req.Q)
	}
	if req.Keywords != nil {
		texts = append(texts, req.Keywords.All...)
		texts = append(texts, req.Keywords.Any...)
		texts = append(texts, req.Keywords.Phrases...)
	}
	joined := strings.ToLower(strings.Join(texts, " "))
	for _, term := range terms {
		if strings.Contains(joined, strings.ToLower(term)) {
			return true
		}
	}
	return false
}

func collectRecordArgs(p *parsedKBCommand) []string {
	out := slices.Clone(p.Positionals)
	if p.Subcommand == "record" && p.BoolFlags["stdin"] && p.HasStdin {
		for _, tok := range strings.FieldsFunc(p.StdinContent, func(r rune) bool {
			return unicode.IsSpace(r) || r == ',' || r == ';' || r == '\'' || r == '"'
		}) {
			if tok != "" {
				out = append(out, tok)
			}
		}
	}
	return out
}

func containsToken(pool []string, want string) bool {
	for _, item := range pool {
		if item == want {
			return true
		}
	}
	return false
}

func matchExpectedFlag(p *parsedKBCommand, name string, want any) (bool, string) {
	// Boolean expectation
	if wantBool, ok := want.(bool); ok {
		got := p.BoolFlags[name]
		if got != wantBool {
			return false, fmt.Sprintf("flag --%s mismatch: got %t, want %t", name, got, wantBool)
		}
		return true, ""
	}

	// String list subset expectation (e.g. audience: ["本科生"], pool: ["academic"])
	if wantSlice, ok := toStringSlice(want); ok {
		gotSlice := effectiveSliceFlag(p, name)
		for _, w := range wantSlice {
			if !slices.Contains(gotSlice, w) {
				return false, fmt.Sprintf("flag --%s missing %q (got %v)", name, w, gotSlice)
			}
		}
		return true, ""
	}

	// Numeric range expectation (e.g. page-size: {"min": 1, "max": 50})
	if wantMap, ok := want.(map[string]any); ok {
		r, err := parseRangeMap(wantMap)
		if err != nil {
			return false, err.Error()
		}
		got, present, err := effectiveIntFlag(p, name)
		if err != nil {
			return false, fmt.Sprintf("flag --%s: %v", name, err)
		}
		if !present {
			return false, fmt.Sprintf("flag --%s not provided", name)
		}
		if !inIntRange(got, &r) {
			return false, fmt.Sprintf("flag --%s=%d out of expected range", name, got)
		}
		return true, ""
	}

	// Exact integer expectation
	if wantInt, ok := asInt(want); ok {
		got, present, err := effectiveIntFlag(p, name)
		if err != nil {
			return false, fmt.Sprintf("flag --%s: %v", name, err)
		}
		if !present || got != wantInt {
			return false, fmt.Sprintf("flag --%s mismatch: got %d (present=%t), want %d", name, got, present, wantInt)
		}
		return true, ""
	}

	// Exact string expectation
	if wantStr, ok := want.(string); ok {
		got, present := effectiveStringFlag(p, name)
		if !present {
			return false, fmt.Sprintf("flag --%s not provided (want %q)", name, wantStr)
		}
		if name == "base-url" {
			got = strings.TrimRight(strings.TrimSpace(got), "/")
			wantStr = strings.TrimRight(strings.TrimSpace(wantStr), "/")
		}
		if got != wantStr {
			return false, fmt.Sprintf("flag --%s mismatch: got %q, want %q", name, got, wantStr)
		}
		return true, ""
	}

	return false, fmt.Sprintf("unsupported flag expectation for --%s", name)
}

func toStringSlice(v any) ([]string, bool) {
	switch s := v.(type) {
	case []string:
		return s, true
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			str, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, str)
		}
		return out, true
	}
	return nil, false
}

func effectiveSliceFlag(p *parsedKBCommand, name string) []string {
	if vals := p.Flags[name]; len(vals) > 0 {
		return vals
	}
	if p.SearchJSON != nil {
		switch name {
		case "pool":
			if len(p.SearchJSON.Pools) > 0 {
				return p.SearchJSON.Pools
			}
			return []string{"core"}
		case "doc-type":
			return p.SearchJSON.DocTypes
		case "audience":
			return p.SearchJSON.Audiences
		case "all":
			if p.SearchJSON.Keywords != nil {
				return p.SearchJSON.Keywords.All
			}
		case "any":
			if p.SearchJSON.Keywords != nil {
				return p.SearchJSON.Keywords.Any
			}
		case "exclude":
			if p.SearchJSON.Keywords != nil {
				return p.SearchJSON.Keywords.Exclude
			}
		case "phrase":
			if p.SearchJSON.Keywords != nil {
				return p.SearchJSON.Keywords.Phrases
			}
		}
	}
	return nil
}

func effectiveIntFlag(p *parsedKBCommand, name string) (int, bool, error) {
	if p.FlagsSet[name] {
		raw := strings.TrimSpace(lastFlagValue(p.Flags[name]))
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, true, fmt.Errorf("invalid integer %q", raw)
		}
		return n, true, nil
	}
	if p.SearchJSON != nil {
		switch name {
		case "authority-min":
			if p.SearchJSON.AuthorityMin != nil {
				return *p.SearchJSON.AuthorityMin, true, nil
			}
		case "page-size":
			if p.SearchJSON.PageSize > 0 {
				return p.SearchJSON.PageSize, true, nil
			}
		}
	}
	return 0, false, nil
}

func effectiveStringFlag(p *parsedKBCommand, name string) (string, bool) {
	if p.FlagsSet[name] {
		return lastFlagValue(p.Flags[name]), true
	}
	if p.SearchJSON != nil {
		switch name {
		case "cursor":
			if p.SearchJSON.Cursor != nil {
				return *p.SearchJSON.Cursor, true
			}
		case "query":
			if p.SearchJSON.Q != nil {
				return *p.SearchJSON.Q, true
			}
		}
	}
	return "", false
}

func inIntRange(v int, r *IntRange) bool {
	if r.Min != nil && v < *r.Min {
		return false
	}
	if r.Max != nil && v > *r.Max {
		return false
	}
	return true
}
