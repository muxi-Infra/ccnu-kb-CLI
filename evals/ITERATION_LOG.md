# Skill 迭代与评测日志（ccnu-kb-cli）

本文件维护 `skills/ccnu-kb-cli/SKILL.md` 的迭代与双层评测**总览看板**；每次测试的完整归因明细按批次独立存放在同目录 `iterations/<run-id>.md`（均纳入 Git 版本管理，原始 Trace 与逐条结果保留在本地 `evals/runs/<run-id>/`）。

> 导出新批次记录：`go run ./evals --export-log <run-id> [--compare-base <base-id>] --log-file evals/ITERATION_LOG.md --history-file evals/history.jsonl`

## 总览看板

| 日期 | Run ID | Skill 版本 (`sha`) | 模型 / Runner | 后端 | 轮数 | 首次通过率 (`Δ`) | Trigger | CLI | Judge | CLI 调用 (`均/总`) | Agent 均耗 | 总均耗 | 基建错误 | 结论 |
|---|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|
| 2026-12-25 | [`20261225-092256.883706900-agy`](iterations/20261225-092256.883706900-agy.md) | `unversioned` (`01269b5947a7`) | `gemini-helium-medium` / `agy` | live | 1 | 50.0% (-10.0 pp) | 80.0% | 60.0% | 100.0% (7/7) | 5.6 / 84 | 47.6s | 64.5s | 15.0% | Invalid 环境异常作废 |
| 2026-12-25 | [`20261225-081551.426231000-agy`](iterations/20261225-081551.426231000-agy.md) | `v1.0-baseline` (`14b883efc410`) | `gemini-helium-medium` / `agy` | live | 1 | 60.0% (基线) | 80.0% | 60.0% | 100.0% (10/10) | 6.2 / 94 | 46.9s | 63.3s | 5.0% | 基线建档 (Iterate) |
