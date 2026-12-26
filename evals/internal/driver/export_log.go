package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"ccnu-kb-cli/internal/evalrun"
)

const (
	dashboardTableHeader = "| 日期 | Run ID | Skill 版本 (`sha`) | 模型 / Runner | 后端 | 轮数 | 首次通过率 (`Δ`) | Trigger | CLI | Judge | CLI 调用 (`均/总`) | Agent 均耗 | 总均耗 | 基建错误 | 结论 |"
	dashboardTableSep    = "|---|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|"
	entriesMarker        = "<!-- ITERATION_ENTRIES_START -->"
	highCallThreshold    = 8
	highAgentMsThreshold = int64(60000)
)

// HistoryEntry mirrors one compact JSONL line in evals/history.jsonl.
type HistoryEntry struct {
	Date                string         `json:"date"`
	RunID               string         `json:"run_id"`
	BaseRunID           string         `json:"base_run_id,omitempty"`
	GitCommit           string         `json:"git_commit,omitempty"`
	SkillVersion        string         `json:"skill_version"`
	SkillSHA256         string         `json:"skill_sha256,omitempty"`
	DatasetSHA256       string         `json:"dataset_sha256"`
	Runner              string         `json:"runner"`
	Model               string         `json:"model"`
	JudgeRunner         string         `json:"judge_runner,omitempty"`
	JudgeModel          string         `json:"judge_model,omitempty"`
	Backend             string         `json:"backend"`
	Rounds              int            `json:"rounds"`
	Total               int            `json:"total"`
	FirstPassRate       float64        `json:"first_attempt_pass_rate"`
	FirstDeltaPP        *float64       `json:"first_delta_pp,omitempty"`
	FinalPassRate       float64        `json:"final_pass_rate"`
	TriggerAccuracy     float64        `json:"trigger_accuracy"`
	CLIParamAccuracy    float64        `json:"cli_param_accuracy"`
	CommandMatchRate    float64        `json:"first_command_match_rate"`
	JudgeAccuracy       float64        `json:"judge_accuracy"`
	InfraErrorRate      float64        `json:"first_infrastructure_error_rate"`
	UnstableCases       int            `json:"unstable_cases"`
	TotalCLICalls       int            `json:"total_cli_calls"`
	AvgCLICallsExpected float64        `json:"avg_cli_calls_expected"`
	MaxCLICalls         int            `json:"max_cli_calls"`
	MaxCLICallsCase     string         `json:"max_cli_calls_case,omitempty"`
	TotalDurationMs     int64          `json:"total_duration_ms"`
	AvgDurationMs       float64        `json:"avg_duration_ms"`
	P50DurationMs       int64          `json:"p50_duration_ms"`
	MaxDurationMs       int64          `json:"max_duration_ms"`
	MaxDurationCase     string         `json:"max_duration_case,omitempty"`
	AvgAgentDurationMs  float64        `json:"avg_agent_duration_ms"`
	AvgJudgeDurationMs  float64        `json:"avg_judge_duration_ms"`
	FailureTypes        map[string]int `json:"first_failure_types,omitempty"`
}

type loadedBatch struct {
	dir      string
	summary  summary
	manifest evalrun.Manifest
	firsts   []EvalResult
	date     string
}

func loadCompletedBatch(runsDir, id string) (loadedBatch, error) {
	id = strings.TrimSpace(id)
	if !evalrun.ValidID(id) {
		return loadedBatch{}, fmt.Errorf("invalid run ID %q", id)
	}
	dir := filepath.Join(runsDir, id)
	sumPath := filepath.Join(dir, "summary.json")
	info, err := os.Stat(sumPath)
	if err != nil {
		return loadedBatch{}, fmt.Errorf("read completed batch %q: %w", id, err)
	}
	rawSum, err := os.ReadFile(sumPath)
	if err != nil {
		return loadedBatch{}, fmt.Errorf("read completed batch %q: %w", id, err)
	}
	var s summary
	if err := json.Unmarshal(rawSum, &s); err != nil {
		return loadedBatch{}, fmt.Errorf("invalid summary for %s: %w", id, err)
	}
	if s.RunID != id || s.Dataset == "" || s.Rounds < 1 || len(s.Cases) == 0 || s.Total != len(s.Cases)*s.Rounds {
		return loadedBatch{}, fmt.Errorf("incomplete or unsupported summary for %s", id)
	}
	hydrateSummaryEfficiency(dir, &s)

	var m evalrun.Manifest
	if rawCfg, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(rawCfg, &m)
	}

	var firsts []EvalResult
	_ = evalrun.ReadJournal(filepath.Join(dir, "results.jsonl"), func(r EvalResult) error {
		if r.Attempt == 1 {
			firsts = append(firsts, r)
		}
		return nil
	})
	order := make(map[string]int, len(s.Cases))
	for i, c := range s.Cases {
		order[c.ID] = i
	}
	slices.SortStableFunc(firsts, func(a, b EvalResult) int {
		if a.RepeatIndex != b.RepeatIndex {
			return a.RepeatIndex - b.RepeatIndex
		}
		return order[a.ID] - order[b.ID]
	})

	dateStr := info.ModTime().UTC().Format("2006-01-02")
	if len(id) >= 8 {
		if t, err := time.Parse("20060102", id[:8]); err == nil {
			dateStr = t.Format("2006-01-02")
		}
	}
	return loadedBatch{dir: dir, summary: s, manifest: m, firsts: firsts, date: dateStr}, nil
}

func exportIterationLog(cfg Config) error {
	if cfg.existing() || cfg.RunID != "" || cfg.Repeat > 1 || cfg.OnlyIDs != "" || cfg.Compare != "" {
		return errors.New("--export-log does not execute, filter or multi-compare batches")
	}
	if cfg.RunsDir == "" {
		cfg.RunsDir = filepath.Join("evals", "runs")
	}
	target, err := loadCompletedBatch(cfg.RunsDir, cfg.ExportLog)
	if err != nil {
		return err
	}
	var base *loadedBatch
	if strings.TrimSpace(cfg.CompareBase) != "" {
		if strings.TrimSpace(cfg.CompareBase) == target.summary.RunID {
			return errors.New("--compare-base must differ from --export-log run ID")
		}
		b, err := loadCompletedBatch(cfg.RunsDir, cfg.CompareBase)
		if err != nil {
			return err
		}
		if b.summary.Dataset != target.summary.Dataset || len(b.summary.Cases) != len(target.summary.Cases) {
			return fmt.Errorf("dataset or case selection mismatch between %s and baseline %s", target.summary.RunID, b.summary.RunID)
		}
		base = &b
	}

	skillVer := firstNonEmpty(target.summary.SkillVersion, target.manifest.SkillVersion, strings.TrimSpace(cfg.SkillVersion), "unversioned")
	dashRow := buildDashboardRow(target, base, skillVer)
	detailSec := buildDetailedSection(target, base, skillVer)
	histEntry := buildHistoryEntry(target, base, skillVer)

	// Pre-validate target files before writing anything so partial updates never happen.
	var existingHistory []HistoryEntry
	if cfg.HistoryFile != "" {
		err := evalrun.ReadJournal(cfg.HistoryFile, func(e HistoryEntry) error {
			if e.RunID == target.summary.RunID {
				return fmt.Errorf("run %q is already recorded in %s", target.summary.RunID, cfg.HistoryFile)
			}
			existingHistory = append(existingHistory, e)
			return nil
		})
		if err != nil {
			return err
		}
	}

	var updatedLog []byte
	if cfg.LogFile != "" {
		updatedLog, err = prepareUpdatedLogFile(cfg.LogFile, target.summary.RunID, dashRow, detailSec)
		if err != nil {
			return err
		}
	}

	snippet := fmt.Sprintf("<!-- 看板行 -->\n%s\n\n%s\n", dashRow, detailSec)
	if cfg.OutputPath != "" {
		if err := evalrun.Atomic(cfg.OutputPath, func(w io.Writer) error {
			_, err := io.WriteString(w, snippet)
			return err
		}); err != nil {
			return err
		}
	}
	if cfg.LogFile != "" {
		if err := evalrun.Atomic(cfg.LogFile, func(w io.Writer) error {
			_, err := w.Write(updatedLog)
			return err
		}); err != nil {
			return err
		}
	}
	if cfg.HistoryFile != "" {
		all := append(existingHistory, histEntry)
		if err := evalrun.Atomic(cfg.HistoryFile, func(w io.Writer) error {
			enc := json.NewEncoder(w)
			enc.SetEscapeHTML(false)
			for _, item := range all {
				if err := enc.Encode(item); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if cfg.LogFile == "" && cfg.OutputPath == "" {
		fmt.Print(snippet)
	}
	return nil
}

func prepareUpdatedLogFile(path, runID, dashRow, detailSec string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		doc := fmt.Sprintf(`# Skill 迭代与评测日志（ccnu-kb-cli）

本文件记录 `+"`skills/ccnu-kb-cli/SKILL.md`"+` 的迭代演进与双层自动化评测结果（纳入 Git 版本管理；原始 Trace 与逐条结果保存在本地 `+"`evals/runs/<run-id>/`"+`）。

> 导出新批次骨架：`+"`go run ./evals --export-log <run-id> [--compare-base <base-id>] --log-file evals/ITERATION_LOG.md --history-file evals/history.jsonl`"+`

## 总览看板

%s
%s
%s

## 迭代与测试明细

%s
%s
`, dashboardTableHeader, dashboardTableSep, dashRow, entriesMarker, detailSec)
		return []byte(doc), nil
	}
	if err != nil {
		return nil, err
	}
	content := strings.ReplaceAll(string(raw), "\r\n", "\n")
	runToken := "`" + runID + "`"
	if strings.Contains(content, "| "+runToken+" |") || strings.Contains(content, "**Run ID**："+runToken) {
		return nil, fmt.Errorf("run %q is already recorded in %s", runID, path)
	}

	// 1. Insert dashboard row right below the dashboard table separator.
	if idx := strings.Index(content, dashboardTableSep); idx >= 0 {
		insertAt := idx + len(dashboardTableSep)
		content = content[:insertAt] + "\n" + dashRow + content[insertAt:]
	} else {
		return nil, fmt.Errorf("%s is missing the expected dashboard table separator", path)
	}

	// 2. Insert detailed section right after entriesMarker (or "## 迭代与测试明细").
	if idx := strings.Index(content, entriesMarker); idx >= 0 {
		insertAt := idx + len(entriesMarker)
		content = content[:insertAt] + "\n" + detailSec + "\n" + strings.TrimLeft(content[insertAt:], "\n")
	} else if idx := strings.Index(content, "## 迭代与测试明细"); idx >= 0 {
		lineEnd := strings.IndexByte(content[idx:], '\n')
		if lineEnd < 0 {
			content = content + "\n\n" + detailSec + "\n"
		} else {
			insertAt := idx + lineEnd
			content = content[:insertAt] + "\n\n" + detailSec + "\n" + strings.TrimLeft(content[insertAt:], "\n")
		}
	} else {
		content = strings.TrimRight(content, "\n") + "\n\n" + detailSec + "\n"
	}
	return []byte(content), nil
}

func buildHistoryEntry(target loadedBatch, base *loadedBatch, skillVer string) HistoryEntry {
	s := target.summary
	m := target.manifest
	backend := "live"
	if s.Mock || m.Mock {
		backend = "mock"
	} else if s.Runner == "replay" {
		backend = "replay"
	}
	var deltaPtr *float64
	var baseID string
	if base != nil {
		baseID = base.summary.RunID
		d := s.FirstRate - base.summary.FirstRate
		deltaPtr = &d
	}
	var failures map[string]int
	if len(s.Failures) > 0 {
		failures = s.Failures
	}
	return HistoryEntry{
		Date:                target.date,
		RunID:               s.RunID,
		BaseRunID:           baseID,
		GitCommit:           shortHash(m.Commit, 7),
		SkillVersion:        skillVer,
		SkillSHA256:         firstNonEmpty(s.Skill, m.Skill),
		DatasetSHA256:       s.Dataset,
		Runner:              s.Runner,
		Model:               s.Model,
		JudgeRunner:         firstNonEmpty(s.JudgeRunner, m.JudgeRunner),
		JudgeModel:          firstNonEmpty(s.JudgeModel, m.JudgeModel),
		Backend:             backend,
		Rounds:              s.Rounds,
		Total:               s.Total,
		FirstPassRate:       s.FirstRate,
		FirstDeltaPP:        deltaPtr,
		FinalPassRate:       s.FinalRate,
		TriggerAccuracy:     s.TriggerRate,
		CLIParamAccuracy:    s.CLIRate,
		CommandMatchRate:    s.CommandRate,
		JudgeAccuracy:       s.JudgeRate,
		InfraErrorRate:      s.InfraRate,
		UnstableCases:       s.Stability["unstable"],
		TotalCLICalls:       s.TotalCLICalls,
		AvgCLICallsExpected: s.AvgCLICallsExpected,
		MaxCLICalls:         s.MaxCLICalls,
		MaxCLICallsCase:     s.MaxCLICallsCase,
		TotalDurationMs:     s.TotalDurationMs,
		AvgDurationMs:       s.AvgDurationMs,
		P50DurationMs:       s.P50DurationMs,
		MaxDurationMs:       s.MaxDurationMs,
		MaxDurationCase:     s.MaxDurationCase,
		AvgAgentDurationMs:  s.AvgAgentDurationMs,
		AvgJudgeDurationMs:  s.AvgJudgeDurationMs,
		FailureTypes:        failures,
	}
}

func buildDashboardRow(target loadedBatch, base *loadedBatch, skillVer string) string {
	s := target.summary
	m := target.manifest
	skillSha := shortHash(firstNonEmpty(s.Skill, m.Skill), 12)
	skillCell := fmt.Sprintf("`%s`", sanitizeCell(skillVer))
	if skillSha != "-" {
		skillCell = fmt.Sprintf("`%s` (`%s`)", sanitizeCell(skillVer), skillSha)
	}
	modelLabel := firstNonEmpty(s.Model, "default")
	backend := "live"
	if s.Mock || m.Mock {
		backend = "mock"
	} else if s.Runner == "replay" {
		backend = "replay"
	}
	firstCell := fmt.Sprintf("%.1f%% (基线)", s.FirstRate)
	if base != nil {
		firstCell = fmt.Sprintf("%.1f%% (%+.1f pp)", s.FirstRate, s.FirstRate-base.summary.FirstRate)
	}
	judgeCell := fmt.Sprintf("%.1f%% (%d/%d)", s.JudgeRate, s.JudgePassed, s.JudgePassed+s.JudgeFailed)
	if s.JudgePassed+s.JudgeFailed == 0 {
		judgeCell = "SKIP"
	}
	return fmt.Sprintf("| %s | `%s` | %s | `%s` / `%s` | %s | %d | %s | %.1f%% | %.1f%% | %s | %.1f / %d | %s | %s | %.1f%% | 待填写 |",
		target.date,
		s.RunID,
		skillCell,
		sanitizeCell(modelLabel),
		sanitizeCell(s.Runner),
		backend,
		s.Rounds,
		firstCell,
		s.TriggerRate,
		s.CLIRate,
		judgeCell,
		s.AvgCLICallsExpected,
		s.TotalCLICalls,
		fmtSec(s.AvgAgentDurationMs),
		fmtSec(s.AvgDurationMs),
		s.InfraRate,
	)
}

func buildDetailedSection(target loadedBatch, base *loadedBatch, skillVer string) string {
	s := target.summary
	m := target.manifest
	var b bytes.Buffer

	baseLabel := "无（基线批次）"
	if base != nil {
		baseLabel = fmt.Sprintf("`%s`", base.summary.RunID)
	}
	backend := "live（真实后端 / 默认地址）"
	if s.Mock || m.Mock {
		backend = "mock（`--mock-kb-server`）"
	} else if s.Runner == "replay" {
		backend = "replay（离线 Trace 回放）"
	}
	judgeRunner := firstNonEmpty(s.JudgeRunner, m.JudgeRunner)
	judgeModel := firstNonEmpty(s.JudgeModel, m.JudgeModel)
	judgeInfo := "已跳过 (`--skip-judge`)"
	if !m.SkipJudge && (judgeRunner != "" || s.JudgePassed+s.JudgeFailed+s.JudgeErrors > 0) {
		judgeInfo = fmt.Sprintf("`%s` / `%s` (prompt `%s`)",
			firstNonEmpty(judgeRunner, "auto"),
			firstNonEmpty(judgeModel, "default"),
			shortHash(m.JudgePrompt, 12))
	}

	fmt.Fprintf(&b, "---\n\n")
	fmt.Fprintf(&b, "## [%s] %s — 待填写迭代主题\n\n", target.date, skillVer)
	fmt.Fprintf(&b, "### 1. 运行元信息（对齐 `config.json`）\n")
	fmt.Fprintf(&b, "- **Run ID**：`%s`（对比基线：%s）\n", s.RunID, baseLabel)
	fmt.Fprintf(&b, "- **Git Commit**：`%s`\n", shortHash(m.Commit, 7))
	fmt.Fprintf(&b, "- **Skill**：`skills/%s/SKILL.md` | 版本 `%s` | SHA256 `%s`\n",
		firstNonEmpty(m.SkillName, "ccnu-kb-cli"), skillVer, shortHash(firstNonEmpty(s.Skill, m.Skill), 12))
	fmt.Fprintf(&b, "- **数据集 / 裁判**：`%s`（%d 条用例） | Judge：%s\n",
		shortHash(s.Dataset, 12), len(s.Cases), judgeInfo)
	fmt.Fprintf(&b, "- **被测环境**：Runner `%s` | Model `%s` | 后端 %s | 轮数 `rounds=%d`\n",
		s.Runner, firstNonEmpty(s.Model, "default"), backend, s.Rounds)
	fmt.Fprintf(&b, "- **复现命令**：\n  ```powershell\n  %s\n  ```\n\n", buildReproCommand(s, m, skillVer))

	fmt.Fprintf(&b, "### 2. Skill / 评测变更与假设\n")
	fmt.Fprintf(&b, "- **改动点**：\n  1. 待填写（若为纯基线测试或仅切换模型，注明“Skill 无变更”）。\n")
	fmt.Fprintf(&b, "- **预期目标**：待填写。\n\n")

	fmt.Fprintf(&b, "### 3. 双层质量与效率指标快照（对齐 `summary.json`）\n")
	fmt.Fprintf(&b, "| 维度 | 指标 | 本次结果 | 对比基线 (`Δ`) | 说明 |\n")
	fmt.Fprintf(&b, "|---|---|---:|---:|---|\n")
	fmt.Fprintf(&b, "| 总体质量 | 首次通过率 (`first_attempt_pass_rate`) | %.1f%% | %s | `passed=%d, failed=%d, timeout=%d, error=%d` |\n",
		s.FirstRate, deltaPP(s.FirstRate, base, func(x summary) float64 { return x.FirstRate }),
		s.FirstCounts["passed"], s.FirstCounts["failed"], s.FirstCounts["timeout"], s.FirstCounts["error"])
	fmt.Fprintf(&b, "| 总体质量 | 最终通过率 (`final_pass_rate`) | %.1f%% | %s | 重试次数 `retry_attempts=%d` |\n",
		s.FinalRate, deltaPP(s.FinalRate, base, func(x summary) float64 { return x.FinalRate }), s.Retries)
	fmt.Fprintf(&b, "| 稳定性 | 波动用例 (`unstable`) | %d 条 | - | `always_passed=%d, always_failed=%d` |\n",
		s.Stability["unstable"], s.Stability["always_passed"], s.Stability["always_failed"])
	fmt.Fprintf(&b, "| Layer 1 | 触发准确率 (`trigger_accuracy`) | %.1f%% | %s | `%d / %d` |\n",
		s.TriggerRate, deltaPP(s.TriggerRate, base, func(x summary) float64 { return x.TriggerRate }), s.TriggerPassed, s.Total)
	fmt.Fprintf(&b, "| Layer 1 | CLI 参数准确率 (`cli_param_accuracy`) | %.1f%% | %s | `%d / %d`；首次命令命中率 `%.1f%% (%d/%d)` |\n",
		s.CLIRate, deltaPP(s.CLIRate, base, func(x summary) float64 { return x.CLIRate }),
		s.CLIPassed, s.Total, s.CommandRate, s.MatchedCommands, s.ExpectedCommands)

	judgeResultStr := "SKIP"
	if s.JudgePassed+s.JudgeFailed > 0 {
		judgeResultStr = fmt.Sprintf("%.1f%%", s.JudgeRate)
	}
	fmt.Fprintf(&b, "| Layer 2 | 忠实度通过率 (`judge_accuracy`) | %s | %s | `passed=%d, failed=%d, error=%d, skipped=%d` |\n",
		judgeResultStr, deltaJudgePP(s, base), s.JudgePassed, s.JudgeFailed, s.JudgeErrors, s.JudgeSkipped)

	maxCallInfo := fmt.Sprintf("%d 次", s.MaxCLICalls)
	if s.MaxCLICallsCase != "" {
		maxCallInfo = fmt.Sprintf("`%s` (%d 次)", s.MaxCLICallsCase, s.MaxCLICalls)
	}
	fmt.Fprintf(&b, "| 效率-调用 | 正向用例平均 CLI 调用 (`avg_cli_calls_expected`) | %.1f 次 | %s | 全批次总调用 `%d` 次（全量均值 `%.1f`），单用例最高 %s |\n",
		s.AvgCLICallsExpected, deltaNum(s.AvgCLICallsExpected, base, func(x summary) float64 { return x.AvgCLICallsExpected }, "次"),
		s.TotalCLICalls, s.AvgCLICalls, maxCallInfo)

	fmt.Fprintf(&b, "| 效率-耗时 | Agent 平均耗时 (`avg_agent_duration_ms`) | %s | %s | 扣除 Judge 耗时，反映 Skill 与被测模型执行效率 |\n",
		fmtSec(s.AvgAgentDurationMs), deltaSec(s.AvgAgentDurationMs, base, func(x summary) float64 { return x.AvgAgentDurationMs }))

	maxDurInfo := fmtSec(float64(s.MaxDurationMs))
	if s.MaxDurationCase != "" {
		maxDurInfo = fmt.Sprintf("%s (`%s`)", fmtSec(float64(s.MaxDurationMs)), s.MaxDurationCase)
	}
	fmt.Fprintf(&b, "| 效率-耗时 | 端到端耗时 (均 / P50 / 最大) | %s / %s / %s | %s | Judge 均耗 `%s`，全批次累计耗时 `%s` |\n",
		fmtSec(s.AvgDurationMs), fmtSec(float64(s.P50DurationMs)), maxDurInfo,
		deltaSec(s.AvgDurationMs, base, func(x summary) float64 { return x.AvgDurationMs }),
		fmtSec(s.AvgJudgeDurationMs), fmtSec(float64(s.TotalDurationMs)))

	fmt.Fprintf(&b, "| 环境 | 基建错误率 (`first_infrastructure_error_rate`) | %.1f%% | %s | `network_error` / `timeout` / `judge_error` |\n\n",
		s.InfraRate, deltaPP(s.InfraRate, base, func(x summary) float64 { return x.InfraRate }))

	fmt.Fprintf(&b, "**失败类型分布（`first_failure_types`）**：%s\n\n", formatFailureTypes(s.Failures))

	fmt.Fprintf(&b, "### 4. 失败及高消耗用例归因\n")
	fmt.Fprintf(&b, "> **归因四分法**：`Skill 提示词` | `模型能力/波动` | `评测集/判分器` | `环境/后端`\n\n")
	writeNotableCasesTable(&b, target.firsts, s)
	fmt.Fprintf(&b, "\n")

	fmt.Fprintf(&b, "### 5. 结论与下一步\n")
	fmt.Fprintf(&b, "- **决策**：`待填写（Adopt 设为新基线 / Iterate 继续迭代 / Rollback 回退 / Invalid 环境异常作废）`\n")
	fmt.Fprintf(&b, "- **下一步 TODO**：\n  - [ ] 待填写\n")

	return strings.TrimRight(b.String(), "\n")
}

func writeNotableCasesTable(b *bytes.Buffer, firsts []EvalResult, s summary) {
	fmt.Fprintf(b, "| 用例 ID | 状态 / 失败类型 | CLI 次数 | Agent 耗时 | 总耗时 | 归因分类 | 现象与改进动作 |\n")
	fmt.Fprintf(b, "|---|---|---:|---:|---:|---|---|\n")
	if len(firsts) == 0 {
		wrote := false
		for _, c := range s.Cases {
			if c.FirstRate < 100 {
				wrote = true
				status := "failed"
				if len(c.First) > 0 {
					status = c.First[0]
				}
				fmt.Fprintf(b, "| `%s` | `%s` | - | - | - | 待确认 | 首次通过率 %.1f%%，请查看批次归档明细 |\n", c.ID, status, c.FirstRate)
			}
		}
		if !wrote {
			fmt.Fprintf(b, "| - | 全部通过且无异常高消耗用例 | - | - | - | - | - |\n")
		}
		return
	}

	wrote := false
	for _, r := range firsts {
		calls := len(r.CLICalls)
		agentMs := agentDurationMs(r)
		highCost := r.Passed && (calls >= highCallThreshold || agentMs >= highAgentMsThreshold)
		if r.Passed && !highCost {
			continue
		}
		wrote = true
		label := fmt.Sprintf("`%s`", r.Status)
		if r.FailureType != "" && r.FailureType != r.Status {
			label = fmt.Sprintf("`%s` / `%s`", r.Status, r.FailureType)
		} else if highCost {
			label = "`passed` (高消耗观察)"
		}
		idLabel := fmt.Sprintf("`%s`", r.ID)
		if s.Rounds > 1 {
			idLabel = fmt.Sprintf("`%s` (R%d)", r.ID, r.RepeatIndex)
		}
		fmt.Fprintf(b, "| %s | %s | %d | %s | %s | %s | %s |\n",
			idLabel,
			label,
			calls,
			fmtSec(float64(agentMs)),
			fmtSec(float64(r.DurationMs)),
			suggestAttribution(r, highCost),
			summarizeCaseEvidence(r, highCost),
		)
	}
	if !wrote {
		fmt.Fprintf(b, "| - | 全部通过且无高消耗用例 | - | - | - | - | - |\n")
	}
}

func suggestAttribution(r EvalResult, highCost bool) string {
	if highCost {
		return "效率观察"
	}
	switch r.FailureType {
	case "network_error", "timeout", "judge_error", "runner_error", "trace_parse_error":
		return "待确认 (环境/后端)"
	case "false_trigger", "trigger_miss", "unexpected_cli_call":
		return "待确认 (Skill 提示词)"
	default:
		return "待确认"
	}
}

func summarizeCaseEvidence(r EvalResult, highCost bool) string {
	var parts []string
	if len(r.FailureReasons) > 0 {
		parts = append(parts, r.FailureReasons[0])
	} else if r.JudgeCheck != nil && r.JudgeCheck.Status == "failed" && r.JudgeCheck.Reasoning != "" {
		parts = append(parts, r.JudgeCheck.Reasoning)
	}
	if len(r.CLICalls) > 0 {
		firstCmd := r.CLICalls[0].Command
		if highCost {
			parts = append(parts, fmt.Sprintf("共调用 %d 次 CLI，首条：`%s`", len(r.CLICalls), truncateRunes(firstCmd, 72)))
		} else {
			codeStr := "?"
			if r.CLICalls[0].ExitCode != nil {
				codeStr = fmt.Sprintf("%d", *r.CLICalls[0].ExitCode)
			}
			parts = append(parts, fmt.Sprintf("首条命令 (exit=%s)：`%s`", codeStr, truncateRunes(firstCmd, 72)))
		}
	} else if !r.Passed && len(parts) == 0 {
		parts = append(parts, "未记录到 CLI 调用")
	}
	text := strings.Join(parts, "；")
	return sanitizeCell(truncateRunes(text, 160))
}

func buildReproCommand(s summary, m evalrun.Manifest, skillVer string) string {
	args := []string{"go run ./evals", "--runner " + firstNonEmpty(s.Runner, "auto")}
	if s.Model != "" {
		args = append(args, fmt.Sprintf("--model %s", s.Model))
	}
	if s.Mock || m.Mock {
		args = append(args, "--mock-kb-server")
	}
	if m.SkipPermissions {
		args = append(args, "--agy-skip-permissions")
	}
	if m.SkipJudge {
		args = append(args, "--skip-judge")
	} else {
		if jr := firstNonEmpty(s.JudgeRunner, m.JudgeRunner); jr != "" {
			args = append(args, "--judge-runner "+jr)
		}
		if jm := firstNonEmpty(s.JudgeModel, m.JudgeModel); jm != "" {
			args = append(args, "--judge-model "+jm)
		}
	}
	if s.Rounds > 1 {
		args = append(args, fmt.Sprintf("--repeat %d", s.Rounds))
	}
	if skillVer != "" && skillVer != "unversioned" {
		args = append(args, fmt.Sprintf("--skill-version %s", skillVer))
	}
	args = append(args, "--run-id "+s.RunID)
	return strings.Join(args, " ")
}

func formatFailureTypes(failures map[string]int) string {
	if len(failures) == 0 {
		return "无"
	}
	keys := make([]string, 0, len(failures))
	for k := range failures {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("`%s`: %d", k, failures[k]))
	}
	return strings.Join(parts, "，")
}

func deltaPP(cur float64, base *loadedBatch, pick func(summary) float64) string {
	if base == nil {
		return "-"
	}
	return fmt.Sprintf("%+.1f pp", cur-pick(base.summary))
}

func deltaJudgePP(cur summary, base *loadedBatch) string {
	if base == nil || cur.JudgePassed+cur.JudgeFailed == 0 || base.summary.JudgePassed+base.summary.JudgeFailed == 0 {
		return "-"
	}
	return fmt.Sprintf("%+.1f pp", cur.JudgeRate-base.summary.JudgeRate)
}

func deltaNum(cur float64, base *loadedBatch, pick func(summary) float64, unit string) string {
	if base == nil {
		return "-"
	}
	return fmt.Sprintf("%+.1f %s", cur-pick(base.summary), unit)
}

func deltaSec(curMs float64, base *loadedBatch, pick func(summary) float64) string {
	if base == nil {
		return "-"
	}
	return fmt.Sprintf("%+.1fs", (curMs-pick(base.summary))/1000.0)
}

func fmtSec(ms float64) string {
	return fmt.Sprintf("%.1fs", ms/1000.0)
}

func shortHash(h string, n int) string {
	h = strings.TrimSpace(h)
	if h == "" {
		return "-"
	}
	if len(h) > n {
		return h[:n]
	}
	return h
}

func sanitizeCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
