package cmd

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"ccnu-kb-cli/internal/client"
	"ccnu-kb-cli/internal/output"
)

func newRecordCmd(app *App) *cobra.Command {
	var (
		fromStdin   bool
		metaOnly    bool
		maxChars    int
		offsetChars int
		concurrency int
	)

	cmd := &cobra.Command{
		Use:   "record <doc_id> [doc_id...]",
		Short: "按 ID 读取完整记录，支持单条或并发批量读取（GET /v1/records/{doc_id}）",
		Example: `  kbctl record DOC-004049c93f0b2308
  kbctl record DOC-004049c93f0b2308 --max-chars 4000 --offset-chars 0
  kbctl record DOC-1 DOC-2 --meta-only --concurrency 4`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if maxChars < 0 {
				return newValidationError("--max-chars 不能为负数", "传 0 表示不截断")
			}
			if offsetChars < 0 {
				return newValidationError("--offset-chars 不能为负数", "请传入 >= 0 的字符偏移量")
			}
			if concurrency < 1 || concurrency > 10 {
				return newValidationError(
					fmt.Sprintf("--concurrency 超出范围: %d", concurrency),
					"并发数必须在 1 到 10 之间",
				)
			}

			ids, err := collectDocIDs(app, args, fromStdin)
			if err != nil {
				return err
			}
			if len(ids) == 0 {
				return newValidationError("至少需要提供一个 doc_id", "示例: kbctl record DOC-004049c93f0b2308")
			}

			cli := app.newClient()
			if len(ids) == 1 && !fromStdin {
				return runSingleRecord(cmd.Context(), app, cli, ids[0], metaOnly, maxChars, offsetChars)
			}
			return runBatchRecords(cmd.Context(), app, cli, ids, metaOnly, maxChars, offsetChars, concurrency)
		},
	}

	f := cmd.Flags()
	f.BoolVar(&fromStdin, "stdin", false, "从 stdin 按行读取一个或多个 doc_id（强制走批量输出结构）")
	f.BoolVar(&metaOnly, "meta-only", false, "省略正文 content，仅返回元信息、摘要、附件清单与关系")
	f.IntVar(&maxChars, "max-chars", 0, "按字符数截断正文 content（0 表示不截断）")
	f.IntVar(&offsetChars, "offset-chars", 0, "正文 content 起始字符偏移量，配合 --max-chars 分段读取")
	f.IntVar(&concurrency, "concurrency", 4, "批量读取时的最大并发请求数（1-10）")

	return cmd
}

func collectDocIDs(app *App, args []string, fromStdin bool) ([]string, error) {
	var ids []string
	for _, a := range args {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if fromStdin {
		scanner := bufio.NewScanner(app.In)
		for scanner.Scan() {
			if line := strings.TrimSpace(scanner.Text()); line != "" {
				ids = append(ids, line)
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, mapClientError(fmt.Errorf("读取 stdin 失败: %w", err))
		}
	}
	return ids, nil
}

func buildRecordView(rec *client.RecordDetail, metaOnly bool, maxChars, offsetChars int) *output.RecordView {
	view := &output.RecordView{RecordDetail: *rec}
	runes := []rune(rec.Content)
	total := len(runes)

	if metaOnly {
		view.Content = ""
		view.CLI = output.ContentMeta{
			ContentTotalChars:    total,
			ContentOffsetChars:   0,
			ContentReturnedChars: 0,
			ContentTruncated:     total > 0,
		}
		return view
	}

	start := offsetChars
	if start > total {
		start = total
	}
	end := total
	if maxChars > 0 && start+maxChars < end {
		end = start + maxChars
	}
	sliced := runes[start:end]
	view.Content = string(sliced)
	view.CLI = output.ContentMeta{
		ContentTotalChars:    total,
		ContentOffsetChars:   start,
		ContentReturnedChars: len(sliced),
		ContentTruncated:     end < total,
	}
	return view
}

func runSingleRecord(ctx context.Context, app *App, cli *client.Client, id string, metaOnly bool, maxChars, offsetChars int) error {
	rec, meta, err := cli.GetRecord(ctx, id)
	app.logVerbose(http.MethodGet, "/v1/records/"+id, meta)
	if err != nil {
		return mapClientError(err)
	}
	view := buildRecordView(rec, metaOnly, maxChars, offsetChars)
	if app.Opts.Format == "text" {
		output.WriteRecordText(app.Out, view)
		return nil
	}
	return app.writeJSONEnvelope(true, "record", meta.RequestID, view)
}

func runBatchRecords(ctx context.Context, app *App, cli *client.Client, ids []string, metaOnly bool, maxChars, offsetChars, concurrency int) error {
	results := make([]output.BatchRecordItem, len(ids))
	exitCodes := make([]int, len(ids))

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for i, id := range ids {
		wg.Add(1)
		go func(idx int, docID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			rec, meta, err := cli.GetRecord(ctx, docID)
			mu.Lock()
			app.logVerbose(http.MethodGet, "/v1/records/"+docID, meta)
			mu.Unlock()

			if err != nil {
				exitErr := mapClientError(err)
				p := exitErr.Payload
				results[idx] = output.BatchRecordItem{
					ID:        docID,
					OK:        false,
					RequestID: meta.RequestID,
					Error:     &p,
				}
				exitCodes[idx] = exitErr.Code
				return
			}

			results[idx] = output.BatchRecordItem{
				ID:        docID,
				OK:        true,
				RequestID: meta.RequestID,
				Record:    buildRecordView(rec, metaOnly, maxChars, offsetChars),
			}
			exitCodes[idx] = ExitOK
		}(i, id)
	}
	wg.Wait()

	succeeded := 0
	for _, r := range results {
		if r.OK {
			succeeded++
		}
	}
	failed := len(ids) - succeeded
	data := &output.BatchRecordData{
		Total:     len(ids),
		Succeeded: succeeded,
		Failed:    failed,
		Results:   results,
	}

	if app.Opts.Format == "text" {
		output.WriteBatchRecordText(app.Out, data)
	} else if err := app.writeJSONEnvelope(failed == 0, "record", "", data); err != nil {
		return mapClientError(err)
	}

	if failed == 0 {
		return nil
	}
	if succeeded > 0 {
		return &ExitError{Code: ExitPartialSuccess, Silent: true}
	}
	// All failed: if every failure shares the same code (e.g. all 404 or all 503), preserve it.
	code := exitCodes[0]
	for _, c := range exitCodes[1:] {
		if c != code {
			code = ExitGeneral
			break
		}
	}
	return &ExitError{Code: code, Silent: true}
}
