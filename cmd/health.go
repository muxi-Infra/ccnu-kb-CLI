package cmd

import (
	"net/http"

	"github.com/spf13/cobra"

	"ccnu-kb-cli/internal/output"
)

func newInfoCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "info",
		Short: "获取服务元信息（GET /）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info, meta, err := app.newClient().Info(cmd.Context())
			app.logVerbose(http.MethodGet, "/", meta)
			if err != nil {
				return mapClientError(err)
			}
			if app.Opts.Format == "text" {
				output.WriteInfoText(app.Out, info)
				return nil
			}
			return app.writeJSONEnvelope(true, "info", meta.RequestID, info)
		},
	}
}

func newHealthCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "存活探针（GET /v1/healthz）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			resp, meta, err := app.newClient().Healthz(cmd.Context())
			app.logVerbose(http.MethodGet, "/v1/healthz", meta)
			if err != nil {
				return mapClientError(err)
			}
			if app.Opts.Format == "text" {
				output.WriteHealthText(app.Out, resp)
				return nil
			}
			return app.writeJSONEnvelope(true, "health", meta.RequestID, resp)
		},
	}
}

func newReadyCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "ready",
		Short: "就绪探针，检查 PG/ES/Qdrant/MinIO/交付目录（GET /v1/readyz）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			resp, meta, err := app.newClient().Readyz(cmd.Context())
			app.logVerbose(http.MethodGet, "/v1/readyz", meta)
			if err != nil {
				return mapClientError(err)
			}
			if app.Opts.Format == "text" {
				output.WriteReadyText(app.Out, resp)
			} else if err := app.writeJSONEnvelope(resp.OK, "ready", meta.RequestID, resp); err != nil {
				return mapClientError(err)
			}
			if !resp.OK {
				return &ExitError{
					Code:   ExitUnavailable,
					Silent: true,
					Payload: output.ErrorPayload{
						Type:       "dependency_unavailable",
						Code:       "dependency_unavailable",
						HTTPStatus: meta.StatusCode,
						Message:    "至少一个依赖未就绪",
						RequestID:  meta.RequestID,
					},
				}
			}
			return nil
		},
	}
}
