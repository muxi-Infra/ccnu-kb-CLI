package cmd

import (
	"context"
	"errors"
	"net/http"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/output"
)

const (
	ExitOK             = 0
	ExitGeneral        = 1
	ExitValidation     = 2
	ExitUnavailable    = 3
	ExitNotFound       = 4
	ExitPartialSuccess = 5
)

// ExitError carries the process exit code and structured error payload for stderr.
type ExitError struct {
	Code    int
	Payload output.ErrorPayload
	// Silent suppresses printing ErrorEnvelope to stderr when stdout already carries full output.
	Silent bool
}

func (e *ExitError) Error() string {
	return e.Payload.Message
}

func newValidationError(message, hint string) *ExitError {
	return &ExitError{
		Code: ExitValidation,
		Payload: output.ErrorPayload{
			Type:    "validation_error",
			Code:    "validation_error",
			Message: message,
			Hint:    hint,
		},
	}
}

func mapClientError(err error) *ExitError {
	if err == nil {
		return nil
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr
	}

	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		payload := output.ErrorPayload{
			Code:       apiErr.Code,
			HTTPStatus: apiErr.StatusCode,
			Message:    apiErr.Message,
			RequestID:  apiErr.RequestID,
		}
		switch apiErr.StatusCode {
		case http.StatusBadRequest:
			payload.Type = "validation_error"
			if apiErr.Code == "invalid_cursor" {
				payload.Hint = "请去掉 --cursor 重新发起检索，或保持与上一页完全一致的查询条件"
			}
			return &ExitError{Code: ExitValidation, Payload: payload}
		case http.StatusUnprocessableEntity:
			payload.Type = "validation_error"
			payload.Hint = "请检查请求参数类型、取值范围，或确保至少提供查询词 q 或正向关键词条件"
			return &ExitError{Code: ExitValidation, Payload: payload}
		case http.StatusNotFound:
			payload.Type = "not_found"
			payload.Hint = "记录不存在或不在当前服务端 APP_MODE 允许的可见性范围内"
			return &ExitError{Code: ExitNotFound, Payload: payload}
		case http.StatusServiceUnavailable:
			payload.Type = "dependency_unavailable"
			payload.Hint = "服务端依赖不可用，可先执行 kbctl ready 检查各依赖状态"
			return &ExitError{Code: ExitUnavailable, Payload: payload}
		default:
			payload.Type = "internal_error"
			return &ExitError{Code: ExitGeneral, Payload: payload}
		}
	}

	var netErr *client.NetworkError
	if errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &ExitError{
			Code: ExitUnavailable,
			Payload: output.ErrorPayload{
				Type:    "network_error",
				Code:    "network_error",
				Message: err.Error(),
				Hint:    "请检查 --base-url（或 CCNU_KB_BASE_URL）是否可达，或适当增大 --timeout",
			},
		}
	}

	return &ExitError{
		Code: ExitGeneral,
		Payload: output.ErrorPayload{
			Type:    "internal_error",
			Code:    "internal_error",
			Message: err.Error(),
		},
	}
}

// ResolveExitError converts any error returned by Cobra ExecuteContext into an ExitError.
// Unknown flags / Cobra argument errors are mapped to ExitValidation (2).
func ResolveExitError(err error) *ExitError {
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr
	}
	return newValidationError(err.Error(), "运行 kbctl --help 查看正确用法")
}
