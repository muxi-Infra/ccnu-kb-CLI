package driver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSubprocessCommand(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		bin  string
		args []string
	}{
		{
			name: "agy",
			cfg:  Config{Runner: "agy", Model: "test", WorkDir: "work dir"},
			bin:  "agy",
			args: []string{"-p", "my prompt", "--output-format", "stream-json", "--mode", "auto", "--model", "test"},
		},
		{
			name: "agy_skip_permissions",
			cfg:  Config{Runner: "agy", Model: "test", WorkDir: "work dir", AgySkipPermissions: true},
			bin:  "agy",
			args: []string{"-p", "my prompt", "--output-format", "stream-json", "--dangerously-skip-permissions", "--model", "test"},
		},
		{
			name: "claude",
			cfg:  Config{Runner: "claude", Model: "test", WorkDir: "work dir"},
			bin:  "claude",
			args: []string{"-p", "my prompt", "--output-format", "stream-json", "--verbose", "--model", "test"},
		},
		{
			name: "codex",
			cfg:  Config{Runner: "codex", Model: "test", WorkDir: "work dir", CodexSandbox: "read-only"},
			bin:  "codex",
			args: []string{"exec", "--json", "--ephemeral", "--skip-git-repo-check", "-C", "work dir", "-s", "read-only", "-m", "test", "my prompt"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bin, args, err := subprocessCommand(tt.cfg, TestCase{Input: "my prompt"})
			if err != nil || bin != tt.bin || !slices.Equal(args, tt.args) {
				t.Fatalf("unexpected invocation: %q %q, %v", bin, args, err)
			}
		})
	}
}

func TestOpenAIToolConversation(t *testing.T) {
	mock := startMockKBServer()
	defer mock.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatCompletionReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer test-token" || req.Model != "test" || len(req.Tools) != 2 {
			t.Error("incorrect request")
		}
		switch len(req.Messages) {
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"load_skill","arguments":"{\"name\":\"ccnu-kb-cli\"}"}}]}}]}`)
		case 4:
			if m := req.Messages[3]; m.Role != "tool" || m.ToolCallID != "a" || !strings.Contains(anyToString(m.Content), "kbctl") {
				t.Error("missing skill response")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"b","type":"function","function":{"name":"run_command","arguments":"{\"command\":\"kbctl info\"}"}}]}}]}`)
		case 6:
			if m := req.Messages[5]; m.Role != "tool" || m.ToolCallID != "b" || !strings.Contains(anyToString(m.Content), "0.2.0-mock") {
				t.Error("missing CLI response")
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
		default:
			t.Errorf("message count: %d", len(req.Messages))
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	cfg := Config{Runner: "openai", SkillName: "ccnu-kb-cli", SkillPath: "../../../skills/ccnu-kb-cli/SKILL.md",
		OpenAIBaseURL: srv.URL, OpenAIAPIKey: "test-token", Model: "test", MaxTurns: 3, Timeout: 5 * time.Second, mockURL: mock.URL}
	tc := TestCase{Input: "info", ShouldTrigger: true, ExpectedCLI: &ExpectedCLI{Subcommand: "info"}}
	tr := executeCase(t.Context(), cfg, tc)
	res := EvaluateCase(tc, tr, cfg.SkillName)
	if !res.Passed || tr.FinalOutput != "ok" || len(tr.CLICalls) != 1 {
		t.Fatalf("unexpected result: %s %v", res.Status, res.FailureReasons)
	}
	var events []json.RawMessage
	if err := json.Unmarshal([]byte(tr.RawTrace), &events); err != nil || len(events) != 5 {
		t.Fatalf("trace events: %d, %v", len(events), err)
	}
}
