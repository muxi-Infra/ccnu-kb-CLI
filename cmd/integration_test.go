//go:build integration

package cmd

import (
	"encoding/json"
	"os"
	"testing"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/output"
)

func liveBaseURL() string {
	if v := os.Getenv("CCNU_KB_BASE_URL"); v != "" {
		return v
	}
	return "http://localhost:8000"
}

func TestIntegrationInfoHealthReady(t *testing.T) {
	baseURL := liveBaseURL()

	stdout, stderr, err := runCLI(t, "", "--base-url", baseURL, "info")
	if err != nil {
		t.Fatalf("live info err: %v (stderr=%q)", err, stderr)
	}
	var infoEnv struct {
		OK   bool            `json:"ok"`
		Data client.RootInfo `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &infoEnv); err != nil || !infoEnv.OK || infoEnv.Data.Service == "" {
		t.Fatalf("unexpected live info: err=%v env=%+v", err, infoEnv)
	}

	stdout, _, err = runCLI(t, "", "--base-url", baseURL, "health")
	if err != nil {
		t.Fatalf("live health err: %v", err)
	}
	var healthEnv struct {
		OK   bool                  `json:"ok"`
		Data client.HealthResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &healthEnv); err != nil || !healthEnv.OK || healthEnv.Data.Status != "ok" {
		t.Fatalf("unexpected live health: err=%v env=%+v", err, healthEnv)
	}

	stdout, _, err = runCLI(t, "", "--base-url", baseURL, "ready")
	if err != nil {
		t.Fatalf("live ready err: %v (stdout=%q)", err, stdout)
	}
	var readyEnv struct {
		OK   bool                  `json:"ok"`
		Data client.ReadyzResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &readyEnv); err != nil || !readyEnv.OK || !readyEnv.Data.OK {
		t.Fatalf("unexpected live ready: err=%v env=%+v", err, readyEnv)
	}
}

func TestIntegrationSearchPaginationAndRecordWorkflow(t *testing.T) {
	baseURL := liveBaseURL()

	// 1. Hybrid search with Chinese audience filter
	stdout, _, err := runCLI(t, "", "--base-url", baseURL, "search", "跨学院转专业怎么申请", "--all", "转专业", "--audience", "本科生", "--page-size", "3")
	if err != nil {
		t.Fatalf("live search err: %v", err)
	}
	var page1 struct {
		OK   bool                  `json:"ok"`
		Data client.SearchResponse `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &page1); err != nil || !page1.OK || len(page1.Data.Items) == 0 {
		t.Fatalf("expected non-empty live search results, err=%v env=%+v", err, page1)
	}

	// 2. Cursor pagination with identical query params
	if page1.Data.NextCursor != nil && *page1.Data.NextCursor != "" {
		stdout, _, err = runCLI(t, "", "--base-url", baseURL, "search", "跨学院转专业怎么申请", "--all", "转专业", "--audience", "本科生", "--page-size", "3", "--cursor", *page1.Data.NextCursor)
		if err != nil {
			t.Fatalf("live search page 2 err: %v", err)
		}
		var page2 struct {
			OK   bool                  `json:"ok"`
			Data client.SearchResponse `json:"data"`
		}
		if err := json.Unmarshal([]byte(stdout), &page2); err != nil || !page2.OK {
			t.Fatalf("unexpected page 2: err=%v env=%+v", err, page2)
		}

		// Mismatched query params with previous cursor must return ExitValidation (2) + invalid_cursor
		_, _, err = runCLI(t, "", "--base-url", baseURL, "search", "另一个完全不同的查询", "--page-size", "3", "--cursor", *page1.Data.NextCursor)
		exitErr := assertExitCode(t, err, ExitValidation, false)
		if exitErr.Payload.Code != "invalid_cursor" {
			t.Fatalf("expected invalid_cursor on mismatched cursor query, got %+v", exitErr.Payload)
		}
	}

	// 3. Batch --meta-only with partial failure (real ID + nonexistent ID -> ExitPartialSuccess 5)
	realID := page1.Data.Items[0].ID
	stdout, stderr, err := runCLI(t, "", "--base-url", baseURL, "record", realID, "DOC-NONEXISTENT-999999", "--meta-only")
	assertExitCode(t, err, ExitPartialSuccess, true)
	if stderr != "" {
		t.Fatalf("expected silent stderr on partial success, got %q", stderr)
	}
	var batch struct {
		OK   bool                   `json:"ok"`
		Data output.BatchRecordData `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &batch); err != nil {
		t.Fatalf("unmarshal live batch: %v", err)
	}
	if batch.OK || batch.Data.Succeeded != 1 || batch.Data.Failed != 1 || batch.Data.Results[0].ID != realID {
		t.Fatalf("unexpected live batch result: %+v", batch)
	}

	// 4. Single record rune-safe paginated read
	stdout, _, err = runCLI(t, "", "--base-url", baseURL, "record", realID, "--max-chars", "100", "--offset-chars", "0")
	if err != nil {
		t.Fatalf("live single record err: %v", err)
	}
	var recEnv struct {
		OK   bool              `json:"ok"`
		Data output.RecordView `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &recEnv); err != nil || !recEnv.OK || recEnv.Data.ID != realID {
		t.Fatalf("unexpected live record: err=%v env=%+v", err, recEnv)
	}
	if recEnv.Data.CLI.ContentTruncated {
		nextOffset := recEnv.Data.CLI.ContentOffsetChars + recEnv.Data.CLI.ContentReturnedChars
		if nextOffset != 100 {
			t.Fatalf("expected nextOffset=100, got %d", nextOffset)
		}
	}

	// 5. Single 404 -> ExitNotFound (4)
	_, _, err = runCLI(t, "", "--base-url", baseURL, "record", "DOC-NONEXISTENT-999999")
	assertExitCode(t, err, ExitNotFound, false)
}
