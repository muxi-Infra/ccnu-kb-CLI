package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
