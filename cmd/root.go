package cmd

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/output"
)

// GlobalOpts holds flags shared across all subcommands.
type GlobalOpts struct {
	BaseURL   string
	Timeout   time.Duration
	Format    string
	Pretty    bool
	RequestID string
	Verbose   bool
}

// App bundles global options and I/O streams so commands are easy to unit test.
type App struct {
	Opts   GlobalOpts
	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
}

// NewRootCmd constructs the root kbctl command tree.
func NewRootCmd(app *App) *cobra.Command {
	if app == nil {
		app = &App{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}
	}

	defaultURL := envOrDefault("CCNU_KB_BASE_URL", "http://localhost:8000")
	defaultFormat := envOrDefault("CCNU_KB_FORMAT", "json")
	defaultTimeout := 15 * time.Second
	rawEnvTimeout := strings.TrimSpace(os.Getenv("CCNU_KB_TIMEOUT"))
	envTimeoutInvalid := false
	if rawEnvTimeout != "" {
		if parsed, err := time.ParseDuration(rawEnvTimeout); err == nil && parsed > 0 {
			defaultTimeout = parsed
		} else {
			envTimeoutInvalid = true
		}
	}

	root := &cobra.Command{
		Use:           "kbctl",
		Short:         "CCNU 知识库服务命令行客户端（面向 AI Agent）",
		Long:          "无状态单次命令式 CLI，对接 ccnu-kb-service 的只读检索与记录读取接口。默认输出紧凑 JSON 到 stdout，错误以结构化 JSON 输出到 stderr。",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			baseURL := strings.TrimSpace(app.Opts.BaseURL)
			parsedURL, err := url.Parse(baseURL)
			if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
				return newValidationError(
					fmt.Sprintf("无效的 --base-url: %q", app.Opts.BaseURL),
					"请提供完整的 http:// 或 https:// 地址，例如 http://localhost:8000",
				)
			}
			app.Opts.BaseURL = baseURL

			f := strings.ToLower(strings.TrimSpace(app.Opts.Format))
			if f != "json" && f != "text" {
				return newValidationError(
					fmt.Sprintf("不支持的输出格式: %q", app.Opts.Format),
					"请使用 --format json 或 --format text",
				)
			}
			app.Opts.Format = f
			if !cmd.Flags().Changed("timeout") && envTimeoutInvalid {
				return newValidationError(
					fmt.Sprintf("环境变量 CCNU_KB_TIMEOUT 无效: %q", rawEnvTimeout),
					"请设置为正数时间间隔（例如 15s），或通过 --timeout 覆盖",
				)
			}
			if app.Opts.Timeout <= 0 {
				return newValidationError("--timeout 必须大于 0", "例如 --timeout 15s")
			}
			return nil
		},
	}

	root.SetIn(app.In)
	root.SetOut(app.Out)
	root.SetErr(app.ErrOut)

	pf := root.PersistentFlags()
	pf.StringVar(&app.Opts.BaseURL, "base-url", defaultURL, "KB 服务根地址 (环境变量 CCNU_KB_BASE_URL)")
	pf.DurationVar(&app.Opts.Timeout, "timeout", defaultTimeout, "单次 HTTP 请求超时时间 (环境变量 CCNU_KB_TIMEOUT)")
	pf.StringVar(&app.Opts.Format, "format", defaultFormat, "输出格式: json | text (环境变量 CCNU_KB_FORMAT)")
	pf.BoolVar(&app.Opts.Pretty, "pretty", false, "美化缩进 JSON 输出（默认紧凑单行以节省 Token）")
	pf.StringVar(&app.Opts.RequestID, "request-id", "", "自定义 X-Request-ID 请求头，便于服务端日志追踪")
	pf.BoolVar(&app.Opts.Verbose, "verbose", false, "向 stderr 输出请求耗时与状态码诊断信息")

	root.AddCommand(
		newInfoCmd(app),
		newHealthCmd(app),
		newReadyCmd(app),
		newSearchCmd(app),
		newRecordCmd(app),
	)

	return root
}

func (a *App) newClient() *client.Client {
	return client.New(a.Opts.BaseURL, a.Opts.Timeout, a.Opts.RequestID)
}

func (a *App) logVerbose(method, path string, meta client.CallMeta) {
	if !a.Opts.Verbose {
		return
	}
	fmt.Fprintf(a.ErrOut, "[kbctl] %s %s -> HTTP %d (%s, request_id=%s)\n",
		method, path, meta.StatusCode, meta.Duration.Round(time.Millisecond), meta.RequestID)
}

func (a *App) writeJSONEnvelope(ok bool, command, requestID string, data any) error {
	return output.WriteJSON(a.Out, output.Envelope{
		OK:        ok,
		Command:   command,
		RequestID: requestID,
		Data:      data,
	}, a.Opts.Pretty)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
