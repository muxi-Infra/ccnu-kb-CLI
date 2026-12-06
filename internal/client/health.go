package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Info calls GET /.
func (c *Client) Info(ctx context.Context) (*RootInfo, CallMeta, error) {
	var out RootInfo
	meta, err := c.doJSON(ctx, http.MethodGet, "/", nil, &out)
	if err != nil {
		return nil, meta, err
	}
	return &out, meta, nil
}

// Healthz calls GET /v1/healthz.
func (c *Client) Healthz(ctx context.Context) (*HealthResponse, CallMeta, error) {
	var out HealthResponse
	meta, err := c.doJSON(ctx, http.MethodGet, "/v1/healthz", nil, &out)
	if err != nil {
		return nil, meta, err
	}
	return &out, meta, nil
}

// Readyz calls GET /v1/readyz.
// Note: ccnu-kb-service returns a valid ReadyzResponse body even on HTTP 503.
// In that case Readyz returns the parsed ReadyzResponse along with nil error so callers
// can inspect every dependency check and decide the exit code.
func (c *Client) Readyz(ctx context.Context) (*ReadyzResponse, CallMeta, error) {
	raw, meta, err := c.doRaw(ctx, http.MethodGet, "/v1/readyz", nil)
	if err != nil {
		return nil, meta, err
	}

	if meta.StatusCode != http.StatusOK && meta.StatusCode != http.StatusServiceUnavailable {
		return nil, meta, parseAPIError(meta, raw)
	}

	var out ReadyzResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		if meta.StatusCode >= 400 {
			return nil, meta, parseAPIError(meta, raw)
		}
		return nil, meta, fmt.Errorf("解析 /v1/readyz 响应失败: %w", err)
	}
	return &out, meta, nil
}
