package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReadyzHandles503WithPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/readyz" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("X-Request-ID"); got != "req-test-1" {
			t.Fatalf("expected X-Request-ID req-test-1, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-test-1")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false,"app_mode":"campus","checks":{"postgres":{"ok":true},"qdrant":{"ok":false,"error":"connection refused"}}}`))
	}))
	defer srv.Close()

	cli := New(srv.URL, 5*time.Second, "req-test-1")
	resp, meta, err := cli.Readyz(context.Background())
	if err != nil {
		t.Fatalf("expected nil err on 503 readyz, got %v", err)
	}
	if meta.StatusCode != http.StatusServiceUnavailable || meta.RequestID != "req-test-1" {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	if resp.OK || resp.Checks["qdrant"].OK || resp.Checks["qdrant"].Error == nil {
		t.Fatalf("unexpected readyz payload: %+v", resp)
	}
}

func TestSearchInvalidCursorMapsToAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "abc123")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_cursor","message":"查询条件已变化，游标失效","request_id":"abc123"}`))
	}))
	defer srv.Close()

	cli := New(srv.URL, 5*time.Second, "")
	q := "转专业"
	_, _, err := cli.Search(context.Background(), SearchRequest{Q: &q, Pools: []string{"core"}, PageSize: 10})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %T (%v)", err, err)
	}
	if apiErr.StatusCode != 400 || apiErr.Code != "invalid_cursor" || apiErr.RequestID != "abc123" {
		t.Fatalf("unexpected apiErr: %+v", apiErr)
	}
}

func TestGetRecordSuccessAnd404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "rec-1")
		if r.URL.Path == "/v1/records/DOC-1" {
			_ = json.NewEncoder(w).Encode(RecordDetail{
				ID:      "DOC-1",
				Title:   "测试通知",
				Content: "你好华师知识库",
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"record_not_found","message":"记录不存在或当前无权访问","request_id":"rec-1"}`))
	}))
	defer srv.Close()

	cli := New(srv.URL, 5*time.Second, "")
	rec, _, err := cli.GetRecord(context.Background(), "DOC-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.ID != "DOC-1" || rec.Title != "测试通知" {
		t.Fatalf("unexpected record: %+v", rec)
	}

	_, _, err = cli.GetRecord(context.Background(), "DOC-MISSING")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 || apiErr.Code != "record_not_found" {
		t.Fatalf("expected 404 record_not_found, got %v", err)
	}
}

func TestGetRecordPathEscapingAndTrailingSlashBaseURL(t *testing.T) {
	var rawPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(RecordDetail{ID: "DOC/1?x=2", Title: "转义测试"})
	}))
	defer srv.Close()

	cli := New(srv.URL+"///", 5*time.Second, "")
	rec, _, err := cli.GetRecord(context.Background(), "DOC/1?x=2")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rawPath != "/v1/records/DOC%2F1%3Fx=2" {
		t.Fatalf("expected escaped path, got %q", rawPath)
	}
	if rec.Title != "转义测试" {
		t.Fatalf("unexpected record: %+v", rec)
	}
}

func TestReadyz503NonJSONAnd500Errors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-ID", "hdr-rid")
		switch r.Header.Get("X-Request-ID") {
		case "proxy-503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("upstream bad gateway"))
		case "err-500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(""))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"app_mode":"public","checks":{}}`))
		}
	}))
	defer srv.Close()

	// 503 with non-JSON proxy body falls back to APIError
	_, _, err := New(srv.URL, 5*time.Second, "proxy-503").Readyz(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 503 || apiErr.Code != "http_503" || apiErr.Message != "upstream bad gateway" || apiErr.RequestID != "hdr-rid" {
		t.Fatalf("unexpected proxy-503 error: %#v", err)
	}

	// 500 with empty body falls back to status text and http_500 code
	_, _, err = New(srv.URL, 5*time.Second, "err-500").Readyz(context.Background())
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 || apiErr.Code != "http_500" || apiErr.Message != http.StatusText(500) {
		t.Fatalf("unexpected err-500 error: %#v", err)
	}
}

func TestParseAPIErrorFastAPIDetailFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "rid-422")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail":[{"loc":["body","page_size"],"msg":"greater than 0"}]}`))
	}))
	defer srv.Close()

	cli := New(srv.URL, 5*time.Second, "")
	q := "转专业"
	_, _, err := cli.Search(context.Background(), SearchRequest{Q: &q})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %v", err)
	}
	if apiErr.StatusCode != 422 || apiErr.Code != "http_422" || apiErr.RequestID != "rid-422" || apiErr.Message == "" {
		t.Fatalf("unexpected 422 APIError: %+v", apiErr)
	}
}

func TestNetworkErrorOnUnreachableHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := srv.URL
	srv.Close()

	cli := New(closedURL, 2*time.Second, "")
	_, _, err := cli.Healthz(context.Background())
	var netErr *NetworkError
	if !errors.As(err, &netErr) {
		t.Fatalf("expected NetworkError, got %T (%v)", err, err)
	}
}
