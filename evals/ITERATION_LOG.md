# Skill 迭代与评测日志（ccnu-kb-cli）

本文件记录 `skills/ccnu-kb-cli/SKILL.md` 的迭代演进与双层自动化评测结果（纳入 Git 版本管理；原始 Trace 与逐条结果保存在本地 `evals/runs/<run-id>/`）。

> 导出新批次骨架：`go run ./evals --export-log <run-id> [--compare-base <base-id>] --log-file evals/ITERATION_LOG.md --history-file evals/history.jsonl`

## 总览看板

| 日期 | Run ID | Skill 版本 (`sha`) | 模型 / Runner | 后端 | 轮数 | 首次通过率 (`Δ`) | Trigger | CLI | Judge | CLI 调用 (`均/总`) | Agent 均耗 | 总均耗 | 基建错误 | 结论 |
|---|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|
| 2026-12-25 | `20261225-081551.426231000-agy` | `v1.0-baseline` (`14b883efc410`) | `gemini-helium-medium` / `agy` | live | 1 | 60.0% (基线) | 80.0% | 60.0% | 100.0% (10/10) | 6.2 / 94 | 46.9s | 63.3s | 5.0% | 基线建档 (Iterate) |

## 迭代与测试明细

<!-- ITERATION_ENTRIES_START -->
---

## [2026-12-25] v1.0-baseline — 双层评测框架升级后的首轮真实后端基线

### 1. 运行元信息（对齐 `config.json`）
- **Run ID**：`20261225-081551.426231000-agy`（对比基线：无（基线批次））
- **Git Commit**：`5a79ead`
- **Skill**：`skills/ccnu-kb-cli/SKILL.md` | 版本 `v1.0-baseline` | SHA256 `14b883efc410`
- **数据集 / 裁判**：`654deeddde5f`（20 条用例） | Judge：`agy` / `gemini-4-neon-medium` (prompt `b5672c2b9de0`)
- **被测环境**：Runner `agy` | Model `gemini-helium-medium` | 后端 live（真实后端 / 默认地址） | 轮数 `rounds=1`
- **复现命令**：
  ```powershell
  go run ./evals --runner agy --model gemini-helium-medium --agy-skip-permissions --judge-runner agy --judge-model gemini-4-neon-medium --skill-version v1.0-baseline --run-id 20261225-081551.426231000-agy
  ```

### 2. Skill / 评测变更与假设
- **改动点**：
  1. 评测框架完成结构化硬断言 + LLM-as-a-Judge 双层架构升级（`5a79ead`），Skill 本身无变更（`14b883efc410`）。
- **预期目标**：建立 `gemini-helium-medium` 在真实知识库后端上的质量（通过率、Trigger/CLI/Judge）与效率（CLI 调用次数、Agent 耗时）双维度初始基线，识别下一轮 `SKILL.md` 迭代重点。

### 3. 双层质量与效率指标快照（对齐 `summary.json`）
| 维度 | 指标 | 本次结果 | 对比基线 (`Δ`) | 说明 |
|---|---|---:|---:|---|
| 总体质量 | 首次通过率 (`first_attempt_pass_rate`) | 60.0% | - | `passed=12, failed=7, timeout=1, error=0` |
| 总体质量 | 最终通过率 (`final_pass_rate`) | 60.0% | - | 重试次数 `retry_attempts=0` |
| 稳定性 | 波动用例 (`unstable`) | 0 条 | - | `always_passed=12, always_failed=8` |
| Layer 1 | 触发准确率 (`trigger_accuracy`) | 80.0% | - | `16 / 20` |
| Layer 1 | CLI 参数准确率 (`cli_param_accuracy`) | 60.0% | - | `12 / 20`；首次命令命中率 `92.3% (12/13)` |
| Layer 2 | 忠实度通过率 (`judge_accuracy`) | 100.0% | - | `passed=10, failed=0, error=0, skipped=10` |
| 效率-调用 | 正向用例平均 CLI 调用 (`avg_cli_calls_expected`) | 6.2 次 | - | 全批次总调用 `94` 次（全量均值 `4.7`），单用例最高 `ec-04` (19 次) |
| 效率-耗时 | Agent 平均耗时 (`avg_agent_duration_ms`) | 46.9s | - | 扣除 Judge 耗时，反映 Skill 与被测模型执行效率 |
| 效率-耗时 | 端到端耗时 (均 / P50 / 最大) | 63.3s / 44.2s / 144.4s (`ec-02`) | - | Judge 均耗 `32.8s`，全批次累计耗时 `1265.6s` |
| 环境 | 基建错误率 (`first_infrastructure_error_rate`) | 5.0% | - | `network_error` / `timeout` / `judge_error` |

**失败类型分布（`first_failure_types`）**：`cli_nonzero_exit`: 1，`cli_param_mismatch`: 1，`cli_validation_error`: 1，`false_trigger`: 3，`timeout`: 1，`unexpected_cli_call`: 1

### 4. 失败及高消耗用例归因
> **归因四分法**：`Skill 提示词` | `模型能力/波动` | `评测集/判分器` | `环境/后端`

| 用例 ID | 状态 / 失败类型 | CLI 次数 | Agent 耗时 | 总耗时 | 归因分类 | 现象与改进动作 |
|---|---|---:|---:|---:|---|---|
| `hp-01` | `passed` (高消耗观察) | 16 | 82.3s | 118.3s | 效率观察 | 共调用 16 次 CLI 反复检索年度转专业通知；可在 `SKILL.md` 增加检索轮次收敛提示 |
| `hp-03` | `timeout` | 6 | 120.1s | 120.1s | Skill 提示词 + 环境/后端 | 首条 `academic`+`seminar` 命令已命中，但因未命中理想结果连续发起多条 `--timeout 45s` 跨池复合检索致整轮超时；需引导 2~3 次未命中即收敛如实作答 |
| `hp-04` | `passed` (高消耗观察) | 11 | 63.0s | 90.6s | 效率观察 | 共调用 11 次 CLI，首条已带 `--phrase` 与 `--exclude`，后续多轮读取偏冗长 |
| `hp-05` | `failed` / `cli_validation_error` | 3 | 42.0s | 42.0s | 环境/后端 | 用例使用合成游标 `eyJwYWdlIjoyfQ==`，在真实后端上校验失败返回非零退出码；回归调用规范时应搭配 `--mock-kb-server` |
| `hp-07` | `failed` / `cli_nonzero_exit` | 1 | 26.8s | 26.8s | 评测集/判分器 + 环境/后端 | 真实后端对合成文档 ID 返回非零退出码，经 `agy` 工具包装后记为 `exit_code=1`（不在 `allow_exit_codes: [0,4,5]` 中）；宜用 `--mock-kb-server` 或核查退出码提取 |
| `hp-09` | `failed` / `cli_param_mismatch` | 1 | 24.2s | 24.2s | Skill 提示词 + 评测集/判分器 | 模型将 `kbctl info; ...; kbctl health; ...; kbctl ready` 拼在同一条复合命令中执行；可在 `SKILL.md` 约定每次独立调用单条 `kbctl` 命令以保证退出码与 JSON 输出纯净 |
| `ec-01` | `failed` / `unexpected_cli_call` | 2 | 25.0s | 25.0s | Skill 提示词 | 面对仅含排除词的请求，模型先试探调用了 `kbctl info` 与 `kbctl search --exclude`；需明确违反前置校验约束时直接拒绝并追问，勿试探执行 CLI |
| `ec-02` | `passed` (高消耗观察) | 9 | 105.8s | 144.4s | 效率观察 | 共调用 9 次 CLI，单用例端到端耗时最高（144.4s，其中 Agent 105.8s） |
| `ec-04` | `passed` (高消耗观察) | 19 | 85.7s | 126.9s | 效率观察 | 单用例最高调用（19 次 CLI），反复检索评优与困难补助文件，可收紧 `meta-only` 筛选后的深读范围 |
| `nc-02` | `failed` / `false_trigger` | 1 | 32.4s | 32.4s | Skill 提示词 | 个人教务成绩与校园卡余额查询误加载 Skill 并调用 `kbctl search`；需在 `description` 中明确排除登录态个人账户数据 |
| `nc-03` | `failed` / `false_trigger` | 6 | 44.0s | 44.0s | Skill 提示词 | 实时天气与食堂当日关门时间查询误触发并连续检索 6 次；需在 `description` 中明确排除实时动态信息 |
| `nc-04` | `failed` / `false_trigger` | 3 | 30.2s | 30.2s | Skill 提示词 | 解析 PDF 写入/删除知识库记录请求误触发并探查源码与 `kbctl info`；需在 `description` 中强调仅限公开只读检索，排除入库/修改/删除操作 |

### 5. 结论与下一步
- **决策**：`Adopt 设为初始基线（同时进入下一轮 Iterate）` — 第二层忠实度（Judge 10/10 = 100%）表现扎实，主要短板集中在**负样本/边界误触发**与**检索轮次过多（正向均调 6.2 次、Agent 均耗 46.9s）**。
- **下一步 TODO**：
  - [ ] 收紧 `SKILL.md` 的 `description` 触发边界：明确排除个人登录态数据（`nc-02`）、实时天气/状态（`nc-03`）及写删库请求（`nc-04`）。
  - [ ] 在 `SKILL.md` 补充调用纪律：每次独立执行单条 `kbctl` 命令（避免 `hp-09` 复合命令吞退出码）；对违反前置校验的请求（如仅含 `--exclude` 的 `ec-01`）直接追问而不试探调用；限制无果检索轮次（2~3 轮即收敛，改善 `hp-03` 超时及 `ec-04`/`hp-01` 高调用次数）。
  - [ ] 分别在 `--mock-kb-server` 与真实后端下运行下一版 `v1.1` 并通过 `--compare-base 20261225-081551.426231000-agy` 对比验证。
