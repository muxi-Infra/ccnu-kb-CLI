package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/output"
)

func runCLI(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := &App{
		In:     strings.NewReader(stdin),
		Out:    &stdout,
		ErrOut: &stderr,
	}
	root := NewRootCmd(app)
	root.SetArgs(args)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

func TestSearchLocalValidation(t *testing.T) {
	_, _, err := runCLI(t, "", "search", "--exclude", "博士")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != ExitValidation {
		t.Fatalf("expected ExitValidation (2), got %v", err)
	}
}

func TestSearchCommandJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req client.SearchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		if req.Q == nil || *req.Q != "跨学院转专业" {
			t.Fatalf("unexpected q: %+v", req.Q)
		}
		if req.Keywords == nil || len(req.Keywords.All) != 1 || req.Keywords.All[0] != "转专业" {
			t.Fatalf("unexpected keywords: %+v", req.Keywords)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "search-1")
		_, _ = w.Write([]byte(`{"items":[{"id":"DOC-1","title":"转专业通知","summary":"摘要","url":"https://example.com","knowledge_pool":"core","doc_type_refined":"notice","authority_tier":2,"visibility":"public","score":0.08}],"next_cursor":null,"truncated":false,"vector_used":true,"took_ms":12}`))
	}))
	defer srv.Close()

	stdout, _, err := runCLI(t, "", "--base-url", srv.URL, "search", "跨学院转专业", "--all", "转专业")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	var env struct {
		OK        bool                  `json:"ok"`
		Command   string                `json:"command"`
		RequestID string                `json:"request_id"`
		Data      client.SearchResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("invalid json stdout %q: %v", stdout, err)
	}
	if !env.OK || env.Command != "search" || env.RequestID != "search-1" || len(env.Data.Items) != 1 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
}

func TestRecordRuneTruncationAndBatchPartialSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "rid-rec")
		switch r.URL.Path {
		case "/v1/records/DOC-1":
			_ = json.NewEncoder(w).Encode(client.RecordDetail{
				ID:      "DOC-1",
				Title:   "长文档",
				Content: "华中师范大学知识库正文测试",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"record_not_found","message":"记录不存在","request_id":"rid-rec"}`))
		}
	}))
	defer srv.Close()

	// Single record with rune-safe slicing
	stdout, _, err := runCLI(t, "", "--base-url", srv.URL, "record", "DOC-1", "--offset-chars", "2", "--max-chars", "4")
	if err != nil {
		t.Fatalf("single record err: %v", err)
	}
	var single struct {
		OK   bool              `json:"ok"`
		Data output.RecordView `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &single); err != nil {
		t.Fatalf("unmarshal single: %v", err)
	}
	if single.Data.Content != "师范大学" || !single.Data.CLI.ContentTruncated || single.Data.CLI.ContentTotalChars != 13 {
		t.Fatalf("unexpected rune slice: content=%q cli=%+v", single.Data.Content, single.Data.CLI)
	}

	// Batch record with partial failure -> ExitPartialSuccess (5)
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-1", "DOC-404", "--meta-only")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != ExitPartialSuccess || !exitErr.Silent {
		t.Fatalf("expected silent ExitPartialSuccess (5), got %v", err)
	}
	var batch struct {
		OK   bool                   `json:"ok"`
		Data output.BatchRecordData `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &batch); err != nil {
		t.Fatalf("unmarshal batch: %v", err)
	}
	if batch.OK || batch.Data.Total != 2 || batch.Data.Succeeded != 1 || batch.Data.Failed != 1 {
		t.Fatalf("unexpected batch result: %+v", batch)
	}
	if batch.Data.Results[0].ID != "DOC-1" || batch.Data.Results[0].Record.Content != "" || batch.Data.Results[1].ID != "DOC-404" {
		t.Fatalf("unexpected batch items: %+v", batch.Data.Results)
	}
}

func assertExitCode(t *testing.T, err error, wantCode int, wantSilent bool) *ExitError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected exit code %d, got nil error", wantCode)
	}
	exitErr := ResolveExitError(err)
	if exitErr.Code != wantCode {
		t.Fatalf("expected exit code %d, got %d (err=%v)", wantCode, exitErr.Code, err)
	}
	if exitErr.Silent != wantSilent {
		t.Fatalf("expected silent=%v, got %v (err=%v)", wantSilent, exitErr.Silent, err)
	}
	return exitErr
}

func TestGlobalFlagsAndEnvPrecedence(t *testing.T) {
	srvEnv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "env-rid")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srvEnv.Close()

	srvFlag := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Request-ID"); got != "custom-rid" {
			t.Fatalf("expected custom X-Request-ID, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "custom-rid")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srvFlag.Close()

	t.Setenv("CCNU_KB_BASE_URL", srvEnv.URL)
	t.Setenv("CCNU_KB_FORMAT", "text")
	t.Setenv("CCNU_KB_TIMEOUT", "5s")

	// Env applies when flags are omitted.
	stdout, stderr, err := runCLI(t, "", "health")
	if err != nil {
		t.Fatalf("health with env failed: %v", err)
	}
	if !strings.Contains(stdout, "status: ok") || stderr != "" {
		t.Fatalf("unexpected text output stdout=%q stderr=%q", stdout, stderr)
	}

	// Explicit flags override env; --verbose writes only to stderr while stdout remains compact single-line JSON.
	stdout, stderr, err = runCLI(t, "", "--base-url", srvFlag.URL, "--format", "json", "--request-id", "custom-rid", "--verbose", "health")
	if err != nil {
		t.Fatalf("health with flag override failed: %v", err)
	}
	trimmed := strings.TrimSuffix(stdout, "\n")
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("expected compact single-line json without --pretty, got %q", stdout)
	}
	if !strings.Contains(stderr, "[kbctl] GET /v1/healthz -> HTTP 200") {
		t.Fatalf("expected verbose log on stderr, got %q", stderr)
	}
	var env output.Envelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil || !env.OK || env.RequestID != "custom-rid" {
		t.Fatalf("unexpected stdout envelope: err=%v env=%+v", err, env)
	}

	// --pretty produces multi-line indented JSON.
	stdout, _, err = runCLI(t, "", "--base-url", srvEnv.URL, "--format", "json", "--pretty", "health")
	if err != nil {
		t.Fatalf("health --pretty failed: %v", err)
	}
	if !strings.Contains(stdout, "\n  \"ok\": true") {
		t.Fatalf("expected indented json with --pretty, got %q", stdout)
	}
}

func TestGlobalFlagValidationAndUnknownFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "invalid format", args: []string{"--format", "yaml", "health"}},
		{name: "zero timeout", args: []string{"--timeout", "0s", "health"}},
		{name: "negative timeout", args: []string{"--timeout", "-1s", "health"}},
		{name: "invalid base-url missing scheme", args: []string{"--base-url", "localhost:8000", "health"}},
		{name: "invalid base-url bad scheme", args: []string{"--base-url", "ftp://localhost:8000", "health"}},
		{name: "invalid base-url malformed", args: []string{"--base-url", "http://[::1", "health"}},
		{name: "invalid base-url empty", args: []string{"--base-url", "   ", "health"}},
		{name: "unknown flag", args: []string{"--nonexistent-flag"}},
		{name: "info extra arg", args: []string{"info", "extra"}},
		{name: "health extra arg", args: []string{"health", "extra"}},
		{name: "ready extra arg", args: []string{"ready", "extra"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runCLI(t, "", tc.args...)
			exitErr := assertExitCode(t, err, ExitValidation, false)
			if exitErr.Payload.Type != "validation_error" {
				t.Fatalf("expected validation_error, got %+v", exitErr.Payload)
			}
		})
	}
}

func TestInfoHealthReadyCommands(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "rid-ops")
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`{"service":"ccnu-kb-service","version":"0.2.0","app_mode":"campus","docs":"/docs","openapi":"/openapi.json"}`))
		case "/v1/healthz":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/readyz":
			if r.Header.Get("X-Request-ID") == "force-unready" {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"ok":false,"app_mode":"campus","checks":{"postgres":{"ok":true},"qdrant":{"ok":false,"error":"down"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"app_mode":"campus","checks":{"postgres":{"ok":true},"elasticsearch":{"ok":true,"version":"8.15.3"},"qdrant":{"ok":true,"collections":1},"minio":{"ok":true,"buckets":[]},"delivery":{"ok":true,"delivery_dir":"/data/delivery"}}}`))
		}
	}))
	defer srv.Close()

	// info JSON & text
	stdout, _, err := runCLI(t, "", "--base-url", srv.URL, "info")
	if err != nil {
		t.Fatalf("info json err: %v", err)
	}
	if !strings.Contains(stdout, `"command":"info"`) || !strings.Contains(stdout, `"app_mode":"campus"`) {
		t.Fatalf("unexpected info stdout: %q", stdout)
	}
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "--format", "text", "info")
	if err != nil || !strings.Contains(stdout, "version:  0.2.0") {
		t.Fatalf("unexpected info text: err=%v stdout=%q", err, stdout)
	}

	// ready 200 JSON & text
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "ready")
	if err != nil || !strings.Contains(stdout, `"ok":true`) {
		t.Fatalf("unexpected ready 200: err=%v stdout=%q", err, stdout)
	}
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "--format", "text", "ready")
	if err != nil || !strings.Contains(stdout, "version=8.15.3") || !strings.Contains(stdout, "collections=1") {
		t.Fatalf("unexpected ready text: err=%v stdout=%q", err, stdout)
	}

	// ready 503 -> ExitUnavailable (3), silent stderr, full check details in stdout JSON
	stdout, stderr, err := runCLI(t, "", "--base-url", srv.URL, "--request-id", "force-unready", "ready")
	assertExitCode(t, err, ExitUnavailable, true)
	if stderr != "" {
		t.Fatalf("expected empty stderr on unready, got %q", stderr)
	}
	var readyEnv struct {
		OK      bool                  `json:"ok"`
		Command string                `json:"command"`
		Data    client.ReadyzResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &readyEnv); err != nil {
		t.Fatalf("invalid ready stdout json: %v (%q)", err, stdout)
	}
	if readyEnv.OK || readyEnv.Command != "ready" || readyEnv.Data.OK || readyEnv.Data.Checks["qdrant"].OK {
		t.Fatalf("unexpected ready unready envelope: %+v", readyEnv)
	}
}

func TestSearchValidationMatrix(t *testing.T) {
	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{name: "no query and no keywords", args: []string{"search"}},
		{name: "whitespace query only", args: []string{"search", "   "}},
		{name: "whitespace --all only", args: []string{"search", "--all", "   "}},
		{name: "whitespace --any only", args: []string{"search", "--any", " , "}},
		{name: "whitespace --phrase only", args: []string{"search", "--phrase", "  "}},
		{name: "input-json whitespace keywords only", args: []string{"search", "--input-json", `{"keywords":{"all":["  "]}}`}},
		{name: "exclude only", args: []string{"search", "--exclude", "博士"}},
		{name: "positional and -q conflict", args: []string{"search", "转专业", "-q", "休学"}},
		{name: "input-json and stdin conflict", stdin: `{"q":"转专业"}`, args: []string{"search", "--input-json", `{"q":"转专业"}`, "--stdin"}},
		{name: "empty input-json and stdin conflict", stdin: `{"q":"转专业"}`, args: []string{"search", "--input-json", "", "--stdin"}},
		{name: "input-json with positional arg", args: []string{"search", "转专业", "--input-json", `{"q":"转专业"}`}},
		{name: "empty input-json with positional arg", args: []string{"search", "转专业", "--input-json", ""}},
		{name: "input-json with normal flag", args: []string{"search", "--input-json", `{"q":"转专业"}`, "--page-size", "5"}},
		{name: "stdin with normal flag", stdin: `{"q":"转专业"}`, args: []string{"search", "--stdin", "--pool", "core"}},
		{name: "invalid input-json syntax", args: []string{"search", "--input-json", `{bad json`}},
		{name: "explicit empty input-json", args: []string{"search", "--input-json", ""}},
		{name: "empty stdin json", stdin: "", args: []string{"search", "--stdin"}},
		{name: "input-json missing q and keywords", args: []string{"search", "--input-json", `{"keywords":{"exclude":["博士"]}}`}},
		{name: "page-size 0", args: []string{"search", "转专业", "--page-size", "0"}},
		{name: "page-size 51", args: []string{"search", "转专业", "--page-size", "51"}},
		{name: "input-json explicit page_size 0", args: []string{"search", "--input-json", `{"q":"转专业","page_size":0}`}},
		{name: "stdin explicit page_size 0", stdin: `{"q":"转专业","page_size":0}`, args: []string{"search", "--stdin"}},
		{name: "input-json negative page-size", args: []string{"search", "--input-json", `{"q":"转专业","page_size":-1}`}},
		{name: "authority-min 0", args: []string{"search", "转专业", "--authority-min", "0"}},
		{name: "authority-min 4", args: []string{"search", "转专业", "--authority-min", "4"}},
		{name: "input-json authority-min out of range", args: []string{"search", "--input-json", `{"q":"转专业","authority_min":4}`}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runCLI(t, tc.stdin, tc.args...)
			assertExitCode(t, err, ExitValidation, false)
		})
	}
}

func TestSearchPayloadConstructionAndStdin(t *testing.T) {
	var gotReq client.SearchRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = client.SearchRequest{}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "s-ok")
		_, _ = w.Write([]byte(`{"items":[],"next_cursor":"CUR-2","truncated":true,"vector_used":false,"took_ms":5}`))
	}))
	defer srv.Close()

	// Multi-arg query + comma-separated & repeated flags + boundary values (page-size=50, authority-min=1)
	stdout, _, err := runCLI(t, "", "--base-url", srv.URL, "search",
		"跨学院", "转专业",
		"--all", "转专业", "--all", "本科生",
		"--any", "报名,申请",
		"--exclude", "博士",
		"--phrase", "跨学院转专业",
		"--pool", "core,academic",
		"--doc-type", "notice,policy",
		"--audience", "本科生",
		"--authority-min", "1",
		"--page-size", "50",
		"--cursor", "CUR-1",
	)
	if err != nil {
		t.Fatalf("search flags err: %v", err)
	}
	if gotReq.Q == nil || *gotReq.Q != "跨学院 转专业" {
		t.Fatalf("unexpected q: %+v", gotReq.Q)
	}
	if gotReq.Keywords == nil || len(gotReq.Keywords.All) != 2 || len(gotReq.Keywords.Any) != 2 || len(gotReq.Keywords.Exclude) != 1 || len(gotReq.Keywords.Phrases) != 1 {
		t.Fatalf("unexpected keywords: %+v", gotReq.Keywords)
	}
	if len(gotReq.Pools) != 2 || gotReq.Pools[0] != "core" || gotReq.Pools[1] != "academic" {
		t.Fatalf("unexpected pools: %+v", gotReq.Pools)
	}
	if gotReq.AuthorityMin == nil || *gotReq.AuthorityMin != 1 || gotReq.PageSize != 50 || gotReq.Cursor == nil || *gotReq.Cursor != "CUR-1" {
		t.Fatalf("unexpected filters: %+v", gotReq)
	}
	if !strings.Contains(stdout, `"next_cursor":"CUR-2"`) {
		t.Fatalf("unexpected stdout: %q", stdout)
	}

	// --stdin defaults pools=["core"] and page_size=10 when omitted
	_, _, err = runCLI(t, `{"keywords":{"phrases":["转专业"]}}`, "--base-url", srv.URL, "search", "--stdin")
	if err != nil {
		t.Fatalf("search --stdin err: %v", err)
	}
	if gotReq.Q != nil || len(gotReq.Pools) != 1 || gotReq.Pools[0] != "core" || gotReq.PageSize != 10 {
		t.Fatalf("unexpected stdin defaults: %+v", gotReq)
	}

	// --format text rendering with BM25 fallback, truncated, and next_cursor
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "--format", "text", "search", "转专业")
	if err != nil {
		t.Fatalf("search text err: %v", err)
	}
	if !strings.Contains(stdout, "BM25 fallback") || !strings.Contains(stdout, "next_cursor=CUR-2") {
		t.Fatalf("unexpected search text output: %q", stdout)
	}
}

func TestSearchServerErrorCodeMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantCode int
		wantType string
		wantHint string
	}{
		{
			name:     "400 invalid_cursor",
			status:   http.StatusBadRequest,
			body:     `{"code":"invalid_cursor","message":"游标失效","request_id":"r400"}`,
			wantCode: ExitValidation,
			wantType: "validation_error",
			wantHint: "--cursor",
		},
		{
			name:     "422 validation error",
			status:   http.StatusUnprocessableEntity,
			body:     `{"detail":[{"loc":["body","page_size"],"msg":"Input should be <= 50"}]}`,
			wantCode: ExitValidation,
			wantType: "validation_error",
			wantHint: "请求参数",
		},
		{
			name:     "503 dependency unavailable",
			status:   http.StatusServiceUnavailable,
			body:     `{"code":"es_down","message":"ES 不可用","request_id":"r503"}`,
			wantCode: ExitUnavailable,
			wantType: "dependency_unavailable",
			wantHint: "kbctl ready",
		},
		{
			name:     "500 internal error",
			status:   http.StatusInternalServerError,
			body:     `{"code":"internal_error","message":"boom","request_id":"r500"}`,
			wantCode: ExitGeneral,
			wantType: "internal_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, _, err := runCLI(t, "", "--base-url", srv.URL, "search", "转专业")
			exitErr := assertExitCode(t, err, tc.wantCode, false)
			if exitErr.Payload.Type != tc.wantType {
				t.Fatalf("expected type %q, got %+v", tc.wantType, exitErr.Payload)
			}
			if tc.wantHint != "" && !strings.Contains(exitErr.Payload.Hint, tc.wantHint) {
				t.Fatalf("expected hint containing %q, got %q", tc.wantHint, exitErr.Payload.Hint)
			}
		})
	}

	// Network timeout -> ExitUnavailable (3)
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"items":[],"took_ms":200}`))
	}))
	defer slowSrv.Close()

	_, _, err := runCLI(t, "", "--base-url", slowSrv.URL, "--timeout", "30ms", "search", "转专业")
	exitErr := assertExitCode(t, err, ExitUnavailable, false)
	if exitErr.Payload.Type != "network_error" {
		t.Fatalf("expected network_error, got %+v", exitErr.Payload)
	}
}

func TestRecordValidationAndRuneSlicingBoundaries(t *testing.T) {
	validationCases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{name: "no doc id", args: []string{"record"}},
		{name: "blank doc id", args: []string{"record", "   "}},
		{name: "stdin empty lines only", stdin: "\r\n  \n\t\r\n", args: []string{"record", "--stdin"}},
		{name: "negative max-chars", args: []string{"record", "DOC-1", "--max-chars", "-1"}},
		{name: "negative offset-chars", args: []string{"record", "DOC-1", "--offset-chars", "-1"}},
		{name: "concurrency 0", args: []string{"record", "DOC-1", "--concurrency", "0"}},
		{name: "concurrency 11", args: []string{"record", "DOC-1", "--concurrency", "11"}},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runCLI(t, tc.stdin, tc.args...)
			assertExitCode(t, err, ExitValidation, false)
		})
	}

	// Rune slicing edge cases: multi-byte Chinese + emoji, offset >= total, exact end, meta-only on empty & non-empty
	parent := &client.RecordRef{ID: "DOC-PARENT", Title: "父通知"}
	latest := "DOC-LATEST"
	attID := "ATT-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "rid-slice")
		switch r.URL.Path {
		case "/v1/records/DOC-EMOJI":
			_ = json.NewEncoder(w).Encode(client.RecordDetail{
				ID:      "DOC-EMOJI",
				Title:   "测试文档",
				Summary: "摘要",
				Content: "华师🎓通知", // 5 runes: 华 师 🎓 通 知
				Attachments: []client.AttachmentInfo{
					{Name: "a.docx", Status: "可读", HasText: true, RecordID: &attID},
				},
				Relations: client.RecordRelations{
					Parent:              parent,
					Orphan:              true,
					LatestInSeriesDocID: &latest,
				},
			})
		case "/v1/records/DOC-EMPTY":
			_ = json.NewEncoder(w).Encode(client.RecordDetail{ID: "DOC-EMPTY", Title: "空正文", Content: ""})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"record_not_found","message":"不存在"}`))
		}
	}))
	defer srv.Close()

	parseSingle := func(t *testing.T, stdout string) output.RecordView {
		t.Helper()
		var env struct {
			OK   bool              `json:"ok"`
			Data output.RecordView `json:"data"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal single: %v (%q)", err, stdout)
		}
		return env.Data
	}

	// Exact end boundary (offset 2, max 3 of 5 runes -> "🎓通知", truncated=false)
	stdout, _, err := runCLI(t, "", "--base-url", srv.URL, "record", "DOC-EMOJI", "--offset-chars", "2", "--max-chars", "3")
	if err != nil {
		t.Fatalf("exact end err: %v", err)
	}
	v := parseSingle(t, stdout)
	if v.Content != "🎓通知" || v.CLI.ContentTruncated || v.CLI.ContentReturnedChars != 3 || v.CLI.ContentTotalChars != 5 {
		t.Fatalf("unexpected exact end slice: content=%q cli=%+v", v.Content, v.CLI)
	}

	// Offset beyond total is clamped to total, returns empty content and truncated=false
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-EMOJI", "--offset-chars", "99", "--max-chars", "10")
	if err != nil {
		t.Fatalf("offset > total err: %v", err)
	}
	v = parseSingle(t, stdout)
	if v.Content != "" || v.CLI.ContentOffsetChars != 5 || v.CLI.ContentReturnedChars != 0 || v.CLI.ContentTruncated {
		t.Fatalf("unexpected out-of-bounds offset slice: content=%q cli=%+v", v.Content, v.CLI)
	}

	// --max-chars 0 returns full remaining content from offset
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-EMOJI", "--offset-chars", "1", "--max-chars", "0")
	if err != nil {
		t.Fatalf("max-chars 0 err: %v", err)
	}
	v = parseSingle(t, stdout)
	if v.Content != "师🎓通知" || v.CLI.ContentTruncated || v.CLI.ContentReturnedChars != 4 {
		t.Fatalf("unexpected max-chars 0 slice: content=%q cli=%+v", v.Content, v.CLI)
	}

	// --meta-only overrides --max-chars/--offset-chars; empty content has content_truncated=false
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-EMOJI", "--meta-only", "--offset-chars", "2", "--max-chars", "2")
	if err != nil {
		t.Fatalf("meta-only non-empty err: %v", err)
	}
	v = parseSingle(t, stdout)
	if v.Content != "" || v.CLI.ContentOffsetChars != 0 || v.CLI.ContentReturnedChars != 0 || !v.CLI.ContentTruncated || v.CLI.ContentTotalChars != 5 {
		t.Fatalf("unexpected meta-only non-empty: content=%q cli=%+v", v.Content, v.CLI)
	}
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-EMPTY", "--meta-only")
	if err != nil {
		t.Fatalf("meta-only empty err: %v", err)
	}
	v = parseSingle(t, stdout)
	if v.CLI.ContentTruncated || v.CLI.ContentTotalChars != 0 {
		t.Fatalf("unexpected meta-only empty: cli=%+v", v.CLI)
	}

	// Single 404 -> ExitNotFound (4) with non-silent error payload
	_, _, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-MISSING")
	exitErr := assertExitCode(t, err, ExitNotFound, false)
	if exitErr.Payload.Type != "not_found" || exitErr.Payload.Code != "record_not_found" {
		t.Fatalf("unexpected 404 payload: %+v", exitErr.Payload)
	}

	// Text output renders orphan, parent, latest_in_series_doc_id, attachments
	stdout, _, err = runCLI(t, "", "--base-url", srv.URL, "--format", "text", "record", "DOC-EMOJI")
	if err != nil {
		t.Fatalf("record text err: %v", err)
	}
	for _, want := range []string{"orphan=true", "DOC-PARENT", "DOC-LATEST", "ATT-1"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected %q in record text output, got %q", want, stdout)
		}
	}
}

func TestRecordBatchStdinOrderingAndAllFailedExitCodes(t *testing.T) {
	var inFlight int32
	var maxInFlight int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(&inFlight, 1)
		for {
			prev := atomic.LoadInt32(&maxInFlight)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
				break
			}
		}
		defer atomic.AddInt32(&inFlight, -1)

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "rid-"+strings.TrimPrefix(r.URL.Path, "/v1/records/"))

		switch r.URL.Path {
		case "/v1/records/DOC-1":
			time.Sleep(25 * time.Millisecond) // slower than DOC-2 to verify order preservation
			_ = json.NewEncoder(w).Encode(client.RecordDetail{ID: "DOC-1", Title: "一", Content: "内容一"})
		case "/v1/records/DOC-2":
			_ = json.NewEncoder(w).Encode(client.RecordDetail{ID: "DOC-2", Title: "二", Content: "内容二"})
		case "/v1/records/DOC-503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"es_down","message":"服务不可用"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"record_not_found","message":"不存在"}`))
		}
	}))
	defer srv.Close()

	// Single ID via --stdin forces batch envelope (Windows CRLF + blank lines handled)
	stdout, _, err := runCLI(t, "\r\nDOC-1\r\n\r\n", "--base-url", srv.URL, "record", "--stdin")
	if err != nil {
		t.Fatalf("single stdin batch err: %v", err)
	}
	var batchEnv struct {
		OK        bool                   `json:"ok"`
		RequestID string                 `json:"request_id"`
		Data      output.BatchRecordData `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &batchEnv); err != nil {
		t.Fatalf("unmarshal single stdin batch: %v", err)
	}
	if !batchEnv.OK || batchEnv.RequestID != "" || batchEnv.Data.Total != 1 || batchEnv.Data.Results[0].RequestID != "rid-DOC-1" {
		t.Fatalf("unexpected single stdin batch envelope: %+v", batchEnv)
	}

	// Positional + --stdin merges IDs and preserves exact input order even when DOC-1 is slower than DOC-2
	stdout, _, err = runCLI(t, "DOC-2\r\n", "--base-url", srv.URL, "record", "DOC-1", "--stdin", "--concurrency", "1")
	if err != nil {
		t.Fatalf("merged batch err: %v", err)
	}
	if err := json.Unmarshal([]byte(stdout), &batchEnv); err != nil {
		t.Fatalf("unmarshal merged batch: %v", err)
	}
	if batchEnv.Data.Total != 2 || batchEnv.Data.Results[0].ID != "DOC-1" || batchEnv.Data.Results[1].ID != "DOC-2" {
		t.Fatalf("input order not preserved: %+v", batchEnv.Data.Results)
	}
	if atomic.LoadInt32(&maxInFlight) > 1 {
		t.Fatalf("expected concurrency <= 1, observed %d", maxInFlight)
	}

	// All failed with identical exit code (all 404) -> ExitNotFound (4), silent stderr, batch JSON on stdout
	stdout, stderr, err := runCLI(t, "", "--base-url", srv.URL, "record", "DOC-404-A", "DOC-404-B")
	assertExitCode(t, err, ExitNotFound, true)
	if stderr != "" {
		t.Fatalf("expected silent stderr on batch all-404, got %q", stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &batchEnv); err != nil || batchEnv.OK || batchEnv.Data.Failed != 2 {
		t.Fatalf("unexpected batch all-404 stdout: err=%v env=%+v", err, batchEnv)
	}

	// All failed with identical exit code (all 503) -> ExitUnavailable (3), silent stderr
	_, stderr, err = runCLI(t, "DOC-503\n", "--base-url", srv.URL, "record", "--stdin")
	assertExitCode(t, err, ExitUnavailable, true)
	if stderr != "" {
		t.Fatalf("expected silent stderr on batch all-503, got %q", stderr)
	}

	// All failed with mixed exit codes (404 + 503) -> ExitGeneral (1), silent stderr
	stdout, stderr, err = runCLI(t, "", "--base-url", srv.URL, "record", "DOC-404", "DOC-503")
	assertExitCode(t, err, ExitGeneral, true)
	if stderr != "" {
		t.Fatalf("expected silent stderr on batch mixed failures, got %q", stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &batchEnv); err != nil || batchEnv.OK || batchEnv.Data.Failed != 2 {
		t.Fatalf("unexpected batch mixed failure stdout: err=%v env=%+v", err, batchEnv)
	}
}

func TestEnvTimeoutAndBaseURLValidationWithFlagOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	// Invalid CCNU_KB_TIMEOUT fails with ExitValidation (2)
	t.Setenv("CCNU_KB_BASE_URL", srv.URL)
	t.Setenv("CCNU_KB_TIMEOUT", "not-a-duration")
	_, _, err := runCLI(t, "", "health")
	assertExitCode(t, err, ExitValidation, false)

	// Negative CCNU_KB_TIMEOUT fails with ExitValidation (2)
	t.Setenv("CCNU_KB_TIMEOUT", "-5s")
	_, _, err = runCLI(t, "", "health")
	assertExitCode(t, err, ExitValidation, false)

	// Explicit --timeout flag overrides invalid CCNU_KB_TIMEOUT
	_, _, err = runCLI(t, "", "--timeout", "5s", "health")
	if err != nil {
		t.Fatalf("expected --timeout flag to override invalid env, got %v", err)
	}

	// Invalid CCNU_KB_BASE_URL fails with ExitValidation (2), but --base-url overrides it
	t.Setenv("CCNU_KB_TIMEOUT", "5s")
	t.Setenv("CCNU_KB_BASE_URL", "not-a-url")
	_, _, err = runCLI(t, "", "health")
	assertExitCode(t, err, ExitValidation, false)

	_, _, err = runCLI(t, "", "--base-url", srv.URL, "health")
	if err != nil {
		t.Fatalf("expected --base-url flag to override invalid env, got %v", err)
	}
}

func TestSearchWhitespaceNormalizationInPayload(t *testing.T) {
	var gotReq client.SearchRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = client.SearchRequest{}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"next_cursor":null,"truncated":false,"vector_used":true,"took_ms":1}`))
	}))
	defer srv.Close()

	_, _, err := runCLI(t, "", "--base-url", srv.URL, "search", " 转专业 ", "--all", " , ", "--pool", "  ")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if gotReq.Q == nil || *gotReq.Q != "转专业" {
		t.Fatalf("expected trimmed q, got %+v", gotReq.Q)
	}
	if gotReq.Keywords != nil {
		t.Fatalf("expected whitespace-only keywords dropped, got %+v", gotReq.Keywords)
	}
	if len(gotReq.Pools) != 1 || gotReq.Pools[0] != "core" {
		t.Fatalf("expected whitespace-only pools defaulted to core, got %+v", gotReq.Pools)
	}
}
