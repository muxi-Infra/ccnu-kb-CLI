package client

import (
	"context"
	"net/http"
)

// Search calls POST /v1/search.
func (c *Client) Search(ctx context.Context, req SearchRequest) (*SearchResponse, CallMeta, error) {
	var out SearchResponse
	meta, err := c.doJSON(ctx, http.MethodPost, "/v1/search", req, &out)
	if err != nil {
		return nil, meta, err
	}
	return &out, meta, nil
}
