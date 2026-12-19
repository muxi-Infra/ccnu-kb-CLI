package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatCompletionReq struct {
	Model       string        `json:"model"`
	Temperature float64       `json:"temperature"`
	Messages    []chatMessage `json:"messages"`
	Tools       []any         `json:"tools"`
}

type chatCompletionResp struct {
	Choices []chatChoice `json:"choices"`
	Error   *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

type chatChoice struct {
	Message      chatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

type openAISession struct {
	cfg       Config
	skillBody string
	trace     Trace
	events    []any
}

func runOpenAI(ctx context.Context, cfg Config, tc TestCase) Trace {
	path := cfg.skillFile()
	body, err := os.ReadFile(path)
	if err != nil {
		return executionError("openai", fmt.Errorf("read skill file %s: %w", path, err))
	}
	s := openAISession{cfg: cfg, skillBody: string(body), trace: Trace{Runner: "openai", CLICalls: []CLICall{}}}
	model := cfg.Model
	if model == "" {
		model = envOrDefault("OPENAI_MODEL", "gpt-4o-mini")
	}
	maxTurns := cfg.MaxTurns
	if maxTurns < 1 {
		maxTurns = 6
	}
	request := chatCompletionReq{
		Model: model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt(cfg, extractSkillDescription(s.skillBody))},
			{Role: "user", Content: tc.Input},
		},
		Tools: openAITools(),
	}
	client := &http.Client{Timeout: cfg.Timeout}
	finished := false
	for turn := 1; turn <= maxTurns; turn++ {
		choice, err := s.complete(ctx, client, request, turn)
		if err != nil {
			s.trace.RunnerExitCode = -1
			s.trace.RunnerError = err.Error()
			break
		}
		msg := choice.Message
		if len(msg.ToolCalls) == 0 {
			s.trace.FinalOutput = anyToString(msg.Content)
			finished = strings.TrimSpace(s.trace.FinalOutput) != "" && choice.FinishReason != "length"
			break
		}
		request.Messages = append(request.Messages, msg)
		for _, call := range msg.ToolCalls {
			content, err := s.executeTool(ctx, call)
			if err != nil {
				return executionError("openai", err)
			}
			request.Messages = append(request.Messages, chatMessage{Role: "tool", ToolCallID: call.ID, Content: content})
		}
	}
	if !finished && s.trace.RunnerError == "" {
		s.trace.RunnerError = "incomplete OpenAI response or max turns reached"
		s.trace.RunnerExitCode = -1
	}
	rawBytes, _ := json.Marshal(s.events)
	s.trace.RawTrace = string(rawBytes)
	return s.trace
}

func (s *openAISession) complete(ctx context.Context, client *http.Client, body chatCompletionReq, turn int) (chatChoice, error) {
	endpoint := strings.TrimRight(s.cfg.OpenAIBaseURL, "/") + "/chat/completions"
	reqBody, err := json.Marshal(body)
	if err != nil {
		return chatChoice{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return chatChoice{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.OpenAIAPIKey)
	resp, err := client.Do(req)
	if err != nil {
		return chatChoice{}, fmt.Errorf("openai request failed: %w", err)
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return chatChoice{}, fmt.Errorf("read openai response: %w", err)
	}
	var response any = json.RawMessage(respBytes)
	if !json.Valid(respBytes) {
		response = string(respBytes)
	}
	s.events = append(s.events, map[string]any{
		"turn":        turn,
		"http_status": resp.StatusCode,
		"response":    response,
	})
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return chatChoice{}, fmt.Errorf("openai HTTP %d: %s", resp.StatusCode, truncateStr(string(respBytes), 400))
	}
	var parsed chatCompletionResp
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return chatChoice{}, fmt.Errorf("decode openai response: %w", err)
	}
	if parsed.Error != nil {
		return chatChoice{}, errors.New(parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return chatChoice{}, errors.New("openai returned empty choices")
	}
	return parsed.Choices[0], nil
}

func truncateStr(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}
