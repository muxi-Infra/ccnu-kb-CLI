package output

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"ccnu-kb-cli/internal/client"
)

// Envelope is the standard JSON response wrapper printed to stdout.
type Envelope struct {
	OK        bool   `json:"ok"`
	Command   string `json:"command"`
	RequestID string `json:"request_id,omitempty"`
	Data      any    `json:"data"`
}

// ErrorPayload is the machine-readable error object printed to stderr.
type ErrorPayload struct {
	Type       string `json:"type"`
	Code       string `json:"code"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Message    string `json:"message"`
	RequestID  string `json:"request_id,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

// ErrorEnvelope wraps ErrorPayload for stderr JSON output.
type ErrorEnvelope struct {
	OK    bool         `json:"ok"`
	Error ErrorPayload `json:"error"`
}

// ContentMeta describes CLI-side content slicing/truncation on a RecordDetail.
type ContentMeta struct {
	ContentTotalChars    int  `json:"content_total_chars"`
	ContentOffsetChars   int  `json:"content_offset_chars"`
	ContentReturnedChars int  `json:"content_returned_chars"`
	ContentTruncated     bool `json:"content_truncated"`
}

// RecordView embeds client.RecordDetail and attaches CLI-computed truncation metadata.
type RecordView struct {
	client.RecordDetail
	CLI ContentMeta `json:"_cli"`
}

// BatchRecordItem represents one entry in a batch record fetch response.
type BatchRecordItem struct {
	ID        string        `json:"id"`
	OK        bool          `json:"ok"`
	RequestID string        `json:"request_id,omitempty"`
	Record    *RecordView   `json:"record,omitempty"`
	Error     *ErrorPayload `json:"error,omitempty"`
}

// BatchRecordData aggregates concurrent record fetches while preserving input order.
type BatchRecordData struct {
	Total     int               `json:"total"`
	Succeeded int               `json:"succeeded"`
	Failed    int               `json:"failed"`
	Results   []BatchRecordItem `json:"results"`
}

// WriteJSON encodes v to w as compact or indented JSON without HTML escaping.
func WriteJSON(w io.Writer, v any, pretty bool) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

// WriteInfoText renders GET / in human-readable form.
func WriteInfoText(w io.Writer, info *client.RootInfo) {
	fmt.Fprintf(w, "service:  %s\n", info.Service)
	fmt.Fprintf(w, "version:  %s\n", info.Version)
	fmt.Fprintf(w, "app_mode: %s\n", info.AppMode)
	fmt.Fprintf(w, "docs:     %s\n", info.Docs)
	fmt.Fprintf(w, "openapi:  %s\n", info.OpenAPI)
}

// WriteHealthText renders GET /v1/healthz in human-readable form.
func WriteHealthText(w io.Writer, h *client.HealthResponse) {
	fmt.Fprintf(w, "status: %s\n", h.Status)
}

// WriteReadyText renders GET /v1/readyz in human-readable form.
func WriteReadyText(w io.Writer, r *client.ReadyzResponse) {
	fmt.Fprintf(w, "ok: %v (app_mode=%s)\n", r.OK, r.AppMode)
	names := make([]string, 0, len(r.Checks))
	for k := range r.Checks {
		names = append(names, k)
	}
	sort.Strings(names)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DEPENDENCY\tOK\tDETAIL")
	for _, name := range names {
		chk := r.Checks[name]
		detail := ""
		switch {
		case !chk.OK && chk.Error != nil:
			detail = *chk.Error
		case chk.Version != nil:
			detail = "version=" + *chk.Version
		case chk.Collections != nil:
			detail = fmt.Sprintf("collections=%d", *chk.Collections)
		case chk.DeliveryDir != nil:
			detail = *chk.DeliveryDir
		case chk.Buckets != nil:
			detail = fmt.Sprintf("buckets=%d", len(chk.Buckets))
		}
		fmt.Fprintf(tw, "%s\t%v\t%s\n", name, chk.OK, detail)
	}
	_ = tw.Flush()
}

// WriteSearchText renders POST /v1/search in human-readable form.
func WriteSearchText(w io.Writer, resp *client.SearchResponse) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tDATE\tPOOL\tTIER\tSCORE\tTITLE")
	for _, item := range resp.Items {
		pub := "-"
		if item.PublishedDate != nil && *item.PublishedDate != "" {
			pub = *item.PublishedDate
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\tT%d\t%.4f\t%s\n",
			item.ID, pub, item.KnowledgePool, item.AuthorityTier, item.Score, item.Title)
	}
	_ = tw.Flush()

	var notes []string
	notes = append(notes, fmt.Sprintf("items=%d", len(resp.Items)))
	notes = append(notes, fmt.Sprintf("took=%dms", resp.TookMs))
	if !resp.VectorUsed {
		notes = append(notes, "vector_used=false(BM25 fallback)")
	}
	if resp.Truncated {
		notes = append(notes, "truncated=true")
	}
	if resp.NextCursor != nil && *resp.NextCursor != "" {
		notes = append(notes, "next_cursor="+*resp.NextCursor)
	}
	fmt.Fprintf(w, "\n[%s]\n", strings.Join(notes, " | "))
}

// WriteRecordText renders a single RecordView in human-readable form.
func WriteRecordText(w io.Writer, rec *RecordView) {
	pub := "-"
	if rec.PublishedDate != nil && *rec.PublishedDate != "" {
		pub = *rec.PublishedDate
	}
	fmt.Fprintf(w, "ID:      %s\n", rec.ID)
	fmt.Fprintf(w, "Title:   %s\n", rec.Title)
	fmt.Fprintf(w, "Date:    %s | Pool: %s | Type: %s | Tier: T%d | Visibility: %s\n",
		pub, rec.KnowledgePool, rec.DocTypeRefined, rec.AuthorityTier, rec.Visibility)
	fmt.Fprintf(w, "Source:  %s (%s)\n", rec.Source, rec.Host)
	fmt.Fprintf(w, "URL:     %s\n", rec.URL)
	if rec.Relations.Orphan {
		fmt.Fprintln(w, "Notice:  [orphan=true] 该附件无父通知，请降级展示")
	}
	if rec.Relations.Parent != nil {
		fmt.Fprintf(w, "Parent:  %s (%s)\n", rec.Relations.Parent.ID, rec.Relations.Parent.Title)
	}
	if rec.Relations.LatestInSeriesDocID != nil && *rec.Relations.LatestInSeriesDocID != "" && *rec.Relations.LatestInSeriesDocID != rec.ID {
		fmt.Fprintf(w, "Latest:  %s (当前记录非版本链最新版)\n", *rec.Relations.LatestInSeriesDocID)
	}
	if len(rec.Attachments) > 0 {
		fmt.Fprintf(w, "Attachments (%d):\n", len(rec.Attachments))
		for _, att := range rec.Attachments {
			rid := "-"
			if att.RecordID != nil {
				rid = *att.RecordID
			}
			fmt.Fprintf(w, "  - %s [status=%s, has_text=%v, record_id=%s]\n", att.Name, att.Status, att.HasText, rid)
		}
	}
	if rec.Summary != "" {
		fmt.Fprintf(w, "\nSummary:\n%s\n", rec.Summary)
	}
	if rec.Content != "" {
		fmt.Fprintf(w, "\nContent (offset=%d, returned=%d/%d, truncated=%v):\n%s\n",
			rec.CLI.ContentOffsetChars, rec.CLI.ContentReturnedChars, rec.CLI.ContentTotalChars, rec.CLI.ContentTruncated, rec.Content)
	}
}

// WriteBatchRecordText renders BatchRecordData in human-readable form.
func WriteBatchRecordText(w io.Writer, data *BatchRecordData) {
	fmt.Fprintf(w, "Batch records: total=%d succeeded=%d failed=%d\n", data.Total, data.Succeeded, data.Failed)
	for i, item := range data.Results {
		fmt.Fprintf(w, "\n--- [%d/%d] %s ---\n", i+1, data.Total, item.ID)
		if item.OK && item.Record != nil {
			WriteRecordText(w, item.Record)
		} else if item.Error != nil {
			fmt.Fprintf(w, "ERROR (%s, HTTP %d): %s\n", item.Error.Code, item.Error.HTTPStatus, item.Error.Message)
		}
	}
}
