package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/output"
)

func newSearchCmd(app *App) *cobra.Command {
	var (
		queryFlag    string
		allTerms     []string
		anyTerms     []string
		excludeTerms []string
		phrases      []string
		pools        []string
		docTypes     []string
		audiences    []string
		authorityMin int
		pageSize     int
		cursor       string
		inputJSON    string
		fromStdin    bool
	)

	cmd := &cobra.Command{
		Use:   "search [query]",
		Short: "混合检索知识库（POST /v1/search）",
		Example: `  kbctl search "跨学院转专业怎么申请"
  kbctl search "转专业" --all 转专业 --any 报名,申请 --page-size 5
  kbctl search --all 转专业 --exclude 博士
  kbctl search --input-json '{"q":"转专业","pools":["core"],"page_size":5}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			inputJSONSet := cmd.Flags().Changed("input-json")
			if inputJSONSet && fromStdin {
				return newValidationError("--input-json 与 --stdin 不能同时使用", "请二选一")
			}

			var req client.SearchRequest
			if inputJSONSet || fromStdin {
				if hasNormalSearchFlags(cmd, args) {
					return newValidationError(
						"使用 --input-json 或 --stdin 时不能同时传常规检索参数",
						"请将所有字段直接写在 JSON 请求体中",
					)
				}
				raw := []byte(inputJSON)
				if fromStdin {
					var err error
					raw, err = io.ReadAll(app.In)
					if err != nil {
						return mapClientError(fmt.Errorf("读取 stdin 失败: %w", err))
					}
				}
				if err := json.Unmarshal(raw, &req); err != nil {
					return newValidationError(
						fmt.Sprintf("解析检索请求 JSON 失败: %v", err),
						"请检查 JSON 语法是否符合 SearchRequest 结构",
					)
				}
				if len(req.Pools) == 0 {
					req.Pools = []string{"core"}
				}
				if !jsonHasKey(raw, "page_size") {
					req.PageSize = 10
				}
			} else {
				req = client.SearchRequest{
					Pools:     pools,
					DocTypes:  docTypes,
					Audiences: audiences,
					PageSize:  pageSize,
				}
				qText := strings.TrimSpace(queryFlag)
				if len(args) > 0 {
					argText := strings.TrimSpace(strings.Join(args, " "))
					if qText != "" && argText != "" {
						return newValidationError("位置参数 [query] 与 -q 不能同时提供", "请只使用其中一种方式")
					}
					if argText != "" {
						qText = argText
					}
				}
				if qText != "" {
					req.Q = &qText
				}
				if len(allTerms)+len(anyTerms)+len(excludeTerms)+len(phrases) > 0 {
					req.Keywords = &client.KeywordSpec{
						All:     allTerms,
						Any:     anyTerms,
						Exclude: excludeTerms,
						Phrases: phrases,
					}
				}
				if cmd.Flags().Changed("authority-min") {
					req.AuthorityMin = &authorityMin
				}
				if cursor != "" {
					req.Cursor = &cursor
				}
			}

			if err := validateSearchRequest(&req); err != nil {
				return err
			}

			resp, meta, err := app.newClient().Search(cmd.Context(), req)
			app.logVerbose(http.MethodPost, "/v1/search", meta)
			if err != nil {
				return mapClientError(err)
			}

			if app.Opts.Format == "text" {
				output.WriteSearchText(app.Out, resp)
				return nil
			}
			return app.writeJSONEnvelope(true, "search", meta.RequestID, resp)
		},
	}

	f := cmd.Flags()
	f.StringVarP(&queryFlag, "query", "q", "", "自然语言查询问题（也可直接作为位置参数传入）")
	f.StringSliceVar(&allTerms, "all", nil, "必须全部命中的关键词（可逗号分隔或重复传参）")
	f.StringSliceVar(&anyTerms, "any", nil, "至少命中一项的关键词")
	f.StringSliceVar(&excludeTerms, "exclude", nil, "命中任一项即排除的关键词")
	f.StringSliceVar(&phrases, "phrase", nil, "必须连续出现的短语")
	f.StringSliceVar(&pools, "pool", []string{"core"}, "知识池（默认 core，可多选）")
	f.StringSliceVar(&docTypes, "doc-type", nil, "精细文档类型过滤（doc_type_refined）")
	f.StringSliceVar(&audiences, "audience", nil, "受众过滤")
	f.IntVar(&authorityMin, "authority-min", 0, "权威级别过滤（1-3，1 最高，传 1 表示只要校级）")
	f.IntVar(&pageSize, "page-size", 10, "每页返回条数（1-50）")
	f.StringVar(&cursor, "cursor", "", "上一页返回的 next_cursor")
	f.StringVar(&inputJSON, "input-json", "", "直接传入完整 SearchRequest JSON 字符串")
	f.BoolVar(&fromStdin, "stdin", false, "从 stdin 读取完整 SearchRequest JSON")

	return cmd
}

func hasNormalSearchFlags(cmd *cobra.Command, args []string) bool {
	if len(args) > 0 {
		return true
	}
	normal := []string{"query", "all", "any", "exclude", "phrase", "pool", "doc-type", "audience", "authority-min", "page-size", "cursor"}
	for _, name := range normal {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

func jsonHasKey(raw []byte, key string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return false
	}
	for k := range fields {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

func cleanStringSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeSearchRequest(req *client.SearchRequest) {
	if req.Q != nil {
		q := strings.TrimSpace(*req.Q)
		if q == "" {
			req.Q = nil
		} else {
			req.Q = &q
		}
	}
	if req.Keywords != nil {
		req.Keywords.All = cleanStringSlice(req.Keywords.All)
		req.Keywords.Any = cleanStringSlice(req.Keywords.Any)
		req.Keywords.Exclude = cleanStringSlice(req.Keywords.Exclude)
		req.Keywords.Phrases = cleanStringSlice(req.Keywords.Phrases)
		if len(req.Keywords.All)+len(req.Keywords.Any)+len(req.Keywords.Exclude)+len(req.Keywords.Phrases) == 0 {
			req.Keywords = nil
		}
	}
	req.Pools = cleanStringSlice(req.Pools)
	if len(req.Pools) == 0 {
		req.Pools = []string{"core"}
	}
	req.DocTypes = cleanStringSlice(req.DocTypes)
	req.Audiences = cleanStringSlice(req.Audiences)
}

func validateSearchRequest(req *client.SearchRequest) error {
	normalizeSearchRequest(req)

	hasQ := req.Q != nil && *req.Q != ""
	hasPositive := req.Keywords != nil && (len(req.Keywords.All) > 0 || len(req.Keywords.Any) > 0 || len(req.Keywords.Phrases) > 0)
	if !hasQ && !hasPositive {
		return newValidationError(
			"至少提供 q 或一个正向匹配条件（keywords.all / any / phrases）",
			"示例: kbctl search \"转专业\" 或 kbctl search --all 转专业",
		)
	}
	if req.PageSize < 1 || req.PageSize > 50 {
		return newValidationError(
			fmt.Sprintf("page_size 超出范围: %d", req.PageSize),
			"page_size 必须在 1 到 50 之间",
		)
	}
	if req.AuthorityMin != nil && (*req.AuthorityMin < 1 || *req.AuthorityMin > 3) {
		return newValidationError(
			fmt.Sprintf("authority_min 超出范围: %d", *req.AuthorityMin),
			"authority_min 必须在 1 到 3 之间（1 最高）",
		)
	}
	return nil
}
