package client

import (
	"context"
	"net/http"
	"net/url"
)

// GetRecord calls GET /v1/records/{doc_id}.
func (c *Client) GetRecord(ctx context.Context, docID string) (*RecordDetail, CallMeta, error) {
	var out RecordDetail
	path := "/v1/records/" + url.PathEscape(docID)
	meta, err := c.doJSON(ctx, http.MethodGet, path, nil, &out)
	if err != nil {
		return nil, meta, err
	}
	return &out, meta, nil
}
