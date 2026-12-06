package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// APIError represents an HTTP 4xx/5xx error returned by ccnu-kb-service.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RequestID  string
}

func (e *APIError) Error() string {
	if e.RequestID != "" {
		return fmt.Sprintf("HTTP %d (%s, request_id=%s): %s", e.StatusCode, e.Code, e.RequestID, e.Message)
	}
	return fmt.Sprintf("HTTP %d (%s): %s", e.StatusCode, e.Code, e.Message)
}

// NetworkError wraps transport-level failures (connection refused, DNS, timeout, etc.).
type NetworkError struct {
	Err error
}

func (e *NetworkError) Error() string {
	return fmt.Sprintf("请求服务失败: %v", e.Err)
}

func (e *NetworkError) Unwrap() error {
	return e.Err
}

// Client is a stateless HTTP client for ccnu-kb-service.
type Client struct {
	baseURL    string
	requestID  string
	httpClient *http.Client
}

// New constructs a Client targeting baseURL with the given timeout and optional X-Request-ID.
func New(baseURL string, timeout time.Duration, requestID string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		requestID:  requestID,
		httpClient: &http.Client{Timeout: timeout},
	}
}

func (c *Client) doRaw(ctx context.Context, method, path string, reqBody any) ([]byte, CallMeta, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return nil, CallMeta{}, fmt.Errorf("编码请求体失败: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return nil, CallMeta{}, fmt.Errorf("构建请求失败: %w", err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.requestID != "" {
		req.Header.Set("X-Request-ID", c.requestID)
	}

	started := time.Now()
	resp, err := c.httpClient.Do(req)
	duration := time.Since(started)
	if err != nil {
		return nil, CallMeta{Duration: duration}, &NetworkError{Err: err}
	}
	defer resp.Body.Close()

	meta := CallMeta{
		StatusCode: resp.StatusCode,
		RequestID:  resp.Header.Get("X-Request-ID"),
		Duration:   duration,
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, meta, &NetworkError{Err: fmt.Errorf("读取响应体失败: %w", err)}
	}

	return raw, meta, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody any, out any) (CallMeta, error) {
	raw, meta, err := c.doRaw(ctx, method, path, reqBody)
	if err != nil {
		return meta, err
	}

	if meta.StatusCode >= 400 {
		return meta, parseAPIError(meta, raw)
	}

	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return meta, fmt.Errorf("解析响应 JSON 失败: %w", err)
		}
	}
	return meta, nil
}

func parseAPIError(meta CallMeta, raw []byte) *APIError {
	var errResp ErrorResponse
	_ = json.Unmarshal(raw, &errResp)

	code := errResp.Code
	if code == "" {
		code = fmt.Sprintf("http_%d", meta.StatusCode)
	}

	msg := errResp.Message
	if msg == "" && errResp.Detail != nil {
		msg = fmt.Sprintf("%v", errResp.Detail)
	}
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	if msg == "" {
		msg = http.StatusText(meta.StatusCode)
	}

	reqID := meta.RequestID
	if errResp.RequestID != "" {
		reqID = errResp.RequestID
	}

	return &APIError{
		StatusCode: meta.StatusCode,
		Code:       code,
		Message:    msg,
		RequestID:  reqID,
	}
}
