# Skill 与 CLI 自动化评测（Evals）

仓库在 `evals/` 目录下提供了面向 `ccnu-kb-cli` Skill 与 `kbctl` CLI 的初始评测数据集和无头自动化评测脚本：

- `evals/dataset.jsonl`：20 条合成评测用例（10 条 `happy_path`、5 条 `edge_case`、5 条 `negative_case`），包含 `id`、`category`、`input`、`should_trigger`、`expected_cli`（结构化命令与参数预期）、`use_judge`、`grading_criteria` 字段。
- `evals/judge_prompt.md`：第二层 LLM-as-a-Judge 二元（`PASS`/`FAIL`）忠实度与质量裁判提示词模板。
- `evals/ITERATION_LOG.md`、`evals/iterations/<run-id>.md` 与 `evals/history.jsonl`：纳入版本管理的 Skill 迭代总览看板、单次测试归因明细文件及机读指标索引（JSONL）。
- `evals/run_eval.go`：命令行入口。可以用 `go run ./evals` 或 `go run ./evals/run_eval.go` 启动，两个入口接受相同参数。用 `go test -v ./evals/...` 运行全部离线评测测试。

> 以下命令均在仓库根目录执行。

## 运行示例

```powershell
# 使用本机 agy 无头运行（--mock-kb-server 可在无真实后端时提供本地模拟服务；不支持沙箱时加 --agy-skip-permissions）
go run ./evals/run_eval.go --runner agy --mock-kb-server --agy-skip-permissions

# 新建指定批次，按 Ctrl+C 停止后可用下一条命令继续
go run ./evals/run_eval.go --runner codex --mock-kb-server --only hp-01,ec-01,nc-01 --run-id smoke-01
go run ./evals/run_eval.go --runner codex --mock-kb-server --only hp-01,ec-01,nc-01 --run-id smoke-01 --resume

# 使用 OpenAI 兼容接口并发评测
$env:OPENAI_API_KEY="sk-..."
$env:OPENAI_BASE_URL="https://api.openai.com/v1"
go run ./evals/run_eval.go --runner openai --model gpt-4o-mini --mock-kb-server --concurrency 4

# 回放已保存的 traces 复算评测指标（不重复调用模型）
go run ./evals/run_eval.go --runner replay --traces-dir evals/runs/smoke-01/traces --only hp-01,ec-01,nc-01
```

## 常用参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--runner` | `auto` | 执行后端：`auto` \| `agy` \| `codex` \| `claude` \| `openai` \| `custom` \| `replay` |
| `--runner-cmd` | 空 | `--runner custom` 时的命令模板（使用 `{prompt}` 占位符） |
| `--mock-kb-server` | `false` | 评测提供的 `kbctl` 固定请求内置模拟服务 |
| `--kb-base-url` | 空 | 强制评测提供的 `kbctl` 请求指定的知识库服务根地址，与 `--mock-kb-server` 互斥 |
| `--dataset` | `evals/dataset.jsonl` | 评测数据集路径 |
| `--runs-dir` | `evals/runs` | 批次归档根目录 |
| `--run-id` | 自动生成 | 使用字母、数字、下划线、连字符和非首尾的点 |
| `--repeat` | `1` | 新批次中每条用例的轮数 |
| `--resume` | `false` | 恢复指定批次的计划 |
| `--append` | 未启用 | 为指定批次追加正整数轮 |
| `--retry-failed` | `false` | 重试每轮最新未通过的用例 |
| `--skill-version` | 空 | 便于识别的 Skill 版本标签（`--export-log` 时可为未标注旧批次补充显示标签） |
| `--compare` | 空 | 逗号分隔的两个及以上批次 ID，可搭配 `--runs-dir` 和 `--output` |
| `--export-log` | 空 | 导出已完成批次的迭代日志看板行与单次明细 Markdown，可搭配 `--compare-base`、`--log-file`、`--log-details-dir`、`--history-file`、`--output` |
| `--compare-base` | 空 | `--export-log` 的对比基线批次 ID（自动计算通过率、CLI 调用与耗时差值） |
| `--log-file` | 空 | `--export-log` 自动创建或前置写入的总览看板路径（如 `evals/ITERATION_LOG.md`），同时在同级 `iterations/` 目录生成 `<run-id>.md` 明细 |
| `--log-details-dir` | 空 | 可选覆盖 `--export-log` 生成单次测试明细文件的目录（默认 `<log-file 所在目录>/iterations`） |
| `--history-file` | 空 | `--export-log` 自动追加的 JSONL 历史索引路径（如 `evals/history.jsonl`） |
| `--output` | `evals/results.jsonl` | 评测模式下默认导出全部尝试的 JSONL；`--compare` 与 `--export-log` 模式下默认为空（指定时导出比较 JSON 或 Markdown 片段） |
| `--replay-round` | `1` | 回放来源的轮次 |
| `--replay-attempt` | `0` | 回放来源的尝试编号，0 取最新 |
| `--traces-dir` | 空 | 回放时作为输入目录，默认读 `evals/traces`。其他模式下额外导出 Trace |
| `--only` / `--ids` | 空 | 仅运行指定用例 ID（逗号分隔，如 `hp-01,ec-01,nc-01`） |
| `--limit` | `0` | 最多运行前 N 条选中用例（0 表示不限制） |
| `--model` | 空 | 覆盖无头后端使用的模型名称 |
| `--judge-runner` | `auto` | 第二层裁判后端：`auto` \| `codex` \| `claude` \| `agy` \| `openai` |
| `--judge-model` | 空 | 可选覆盖裁判模型名（回退 `JUDGE_MODEL` / `OPENAI_MODEL`） |
| `--judge-prompt` | `evals/judge_prompt.md` | 第二层裁判提示词模板路径 |
| `--judge-base-url` | 空 | `--judge-runner openai` 的接口根地址（默认读 `JUDGE_BASE_URL` 或 `OPENAI_BASE_URL`，回退 `https://api.openai.com/v1`） |
| `--judge-api-key` | 空 | `--judge-runner openai` 的 API Key（默认读 `JUDGE_API_KEY` 或 `OPENAI_API_KEY`） |
| `--judge-timeout` | `2m` | 单次 LLM 裁判调用超时时间 |
| `--skip-judge` | `false` | 跳过第二层 LLM 裁判，仅运行第一层代码硬断言 |
| `--concurrency` | `1` | 并发执行用例数 |
| `--timeout` | `2m` | 单条用例超时时间 |
| `--fail-under` | `0` | 首次通过率（%）低于该阈值时返回非 0 退出码（便于 CI 门禁） |

## 选择评测用的知识库后端

| 评测参数 | 评测提供的 `kbctl` 实际请求的地址 |
|---|---|
| 两项均省略 | 依次使用模型命令中的 `--base-url`、环境变量 `CCNU_KB_BASE_URL`、默认值 `http://localhost:8000` |
| `--mock-kb-server` | 评测程序启动的本地 Mock |
| `--kb-base-url URL` | 指定的 `ccnu-kb-service` 根地址。支持 HTTP、HTTPS 和路径前缀，不能包含用户凭据、查询参数或片段 |

`--kb-base-url` 与 `--mock-kb-server` 互斥。两种模式都会先校验模型生成的参数，再固定请求地址，判分仍使用原始命令。例如用例 `hp-10` 要求模型指定 `http://10.10.0.8:8000`，下面的命令会保留这一判分要求，并将实际请求发往测试服务。

```powershell
# 将示例地址替换为 Runner 可访问的知识库服务根地址
go run ./evals --runner codex --kb-base-url https://kb.example.org/api --only hp-10
```

用 `--resume`、`--append` 或 `--retry-failed` 继续批次时，保留原来的后端参数。切换后端需新建批次。固定地址只影响评测提供的 `kbctl`，不改变模型接口（`--openai-base-url`）、其他程序或直接 HTTP 请求的目标。`replay` 仅读取已有 Trace，不发起知识库请求。

## 批次、轮次和重试

每个批次写入 `evals/runs/<run-id>/`，同一时间只允许一个写入进程。省略 `--run-id` 时按本地日期、当日统一递增序号和 Runner 名生成（如 `20261229-01-agy`）。建议固定数据集、用例选择和后端环境，每次只更换模型或 Skill 中的一项，为每种组合新建批次。

| 操作 | 执行范围 | 对统计的影响 |
|---|---|---|
| 新建批次时指定 `--repeat N` | 每条用例独立执行 N 轮 | 每轮都计入首次通过率 |
| `--append N` | 在已有批次追加 N 轮 | 增加独立样本 |
| `--retry-failed` | 对每条用例每轮最新的 `failed`、`error` 或 `timeout` 各重试一次 | 保留首次结果，更新最终结果 |
| `--resume` | 补齐中断的计划，并重试最新的 `error` 和 `timeout` | 跳过已完成的成功及断言失败，保留全部尝试 |

四种操作互斥。继续已有批次时指定原 `--run-id`，保留原有模型、Skill、用例选择和运行设置，去掉 `--repeat`。并发数与门槛可调整。按 Ctrl+C 中断后先用 `--resume` 补齐计划，避免重复追加轮次。

- `config.json` 记录用例 ID、模型、数据集摘要、Skill 版本标签、可读取的 SKILL.md 内容摘要及 Git 提交号等。更换配置时新建批次。`plan.json` 保存计划轮数和待完成的尝试编号。
- `traces/<id>/002-001.json` 是第 2 轮首次尝试的完整 Trace，重试写入 `002-002.json`。原始事件流（`raw_trace`）及所有非业务命令的完整未截断输入输出仅在 Trace 中保存；对于 `use_judge: true` 的用例，`results.jsonl` 会一并记录供裁判核验的 `kbctl` 业务输出 `tool_output`（超长带截断标记）、`final_answer` 和 `judge_check` 详情（`use_judge: false` 的负样本不写入这些字段）。显式指定 `--traces-dir` 的非回放运行还会导出到 `<traces-dir>/<run-id>/<id>/`。
- `results.jsonl` 按完成顺序逐条追加并同步到磁盘。每条记录含 `repeat_index`、`attempt`、`execution_reason`、命令和退出码、各层判分、耗时、相对批次目录的 `trace_path` 和 `trace_sha256`。续跑会校验历史行、Trace 摘要与判分，只忽略未以换行提交的末尾残行。常规评测默认按轮次和数据集顺序额外导出到 `evals/results.jsonl`（可通过 `--output` 覆盖路径；比较模式下 `--output` 默认为空，指定时导出比较 JSON）。
- `summary.json` 中的 `total` 为用例数乘以轮数。`first_attempt_pass_rate` 按各轮首次尝试计算，包含执行错误和超时，用于 `--fail-under`。`final_pass_rate` 和 `pass_rate` 按每轮最新尝试计算。重试不增加分母。例如一条用例运行两轮，首次结果一过一败，失败轮重试成功，首次通过率为 50%，最终通过率为 100%。此外，`summary.json` 按首次尝试汇总效率指标：**CLI 调用次数**（`total_cli_calls`、`avg_cli_calls`、正向预期调用类均值 `avg_cli_calls_expected`、峰值 `max_cli_calls` / `max_cli_calls_case`）与**耗时拆分**（端到端 `total_duration_ms` / `avg_duration_ms` / `p50_duration_ms` / `max_duration_ms`、扣除裁判延迟的纯 Agent 均耗 `avg_agent_duration_ms` 以及裁判均耗 `avg_judge_duration_ms`）。
- `cases` 列出每条用例各轮的首次、最终状态和通过率。按首次结果分为全部通过、部分通过（`unstable`）和从未通过。判断模型稳定性时应多轮实测，并结合 `first_infrastructure_error_rate` 和 `first_failure_types` 排查环境影响。单轮结果只能说明本次表现。

## 对比不同模型和 Skill

`--compare` 只读取已完成批次的汇总，以首个批次为基准，显示整体及用例首次通过率的差异（百分点）、最终通过率、波动用例数、命令匹配数、正向用例平均 CLI 调用次数、Agent 平均耗时和基础设施错误率（旧版未落盘效率字段的批次会自动从同目录 `results.jsonl` 回填计算）。数据集摘要和所选用例必须相同，轮数可以不同。建议使用相同轮数和 Mock 设置，并显式指定模型。版本标签方便识别，实际使用的 Skill 文件由 `--skill-path` 指定。

```powershell
# 复用相同参数。PowerShell 的 @common 会展开参数数组
$common = @("--runner", "openai", "--mock-kb-server", "--concurrency", "4")
go run ./evals @common --run-id base --model gpt-4o-mini --skill-version v1 --repeat 3
go run ./evals @common --run-id base --model gpt-4o-mini --skill-version v1 --append 2
go run ./evals @common --run-id base --model gpt-4o-mini --skill-version v1 --retry-failed
go run ./evals @common --run-id model-b --model gpt-4o --skill-version v1 --repeat 5
# 将下面的路径换成第二版 SKILL.md 所在位置
go run ./evals @common --run-id skill-b --model gpt-4o-mini --skill-path ./skills/v2/SKILL.md --skill-version v2 --repeat 5
go run ./evals --compare base,model-b,skill-b --output comparison.json
```

回放默认选择第 1 轮最新已记录的尝试。指定 `--replay-round 2 --replay-attempt 1` 可复查第 2 轮首次结果。旧版平铺的 `<id>.json`、`.jsonl`、`.log` 和 `.txt` 仍可回放，旧版批次不支持直接续跑或比较。重复回放同一份 Trace 只会复算判分，无法测量模型的随机波动。

## 测试与 Skill 迭代日志

`evals/runs/` 属于本地大体积运行产物（已在 `.gitignore` 忽略）。每次完成有效测试或 `SKILL.md` 迭代后，建议通过 `--export-log` 将指标与明细同步至版本库中的 `evals/ITERATION_LOG.md`（总览看板）、`evals/iterations/<run-id>.md`（单次测试归因明细）与 `evals/history.jsonl`：

- **命名约定**：
  - `--skill-version`：使用语义化迭代标签，如 `v1.0-baseline`、`v1.1-negative-guard`。
  - `--run-id`：推荐使用 `<YYYYMMDD>-<skill版本>-<模型简称>-<mock|live>`（如 `20261226-v1.1-helium-mock`）。

```powershell
# 1. 仅在终端预览导出的看板行与 5 段式迭代记录骨架
go run ./evals --export-log 20261226-v1.1-helium-live --compare-base 20261225-081551.426231000-agy

# 2. 自动前置写入看板行至 evals/ITERATION_LOG.md、在 evals/iterations/<run-id>.md 生成单次明细，并追加一行至 evals/history.jsonl（内置防重校验）
go run ./evals --export-log 20261226-v1.1-helium-live `
  --compare-base 20261225-081551.426231000-agy `
  --log-file evals/ITERATION_LOG.md `
  --history-file evals/history.jsonl
```

导出完成后，打开对应的 `evals/iterations/<run-id>.md` 补全「2. Skill / 评测变更与假设」「4. 失败及高消耗用例归因」与「5. 结论与下一步」，并同步更新 `evals/ITERATION_LOG.md` 看板中的结论列后提交 Git。

## 排查低通过率

先看 `summary.json` 中的 `first_failure_types` 和 `first_command_match_rate`。默认连接真实服务，后端未启动或沙箱拒绝联网时，即使命令正确也会报 `network_error`。只评测调用方式时，建议新建批次并启用 `--mock-kb-server`。本地 Mock 也需要 Runner 能访问回环地址。超时前已记录的匹配命令计入命中率，整条用例仍为 `timeout`。复合命令中只有一次业务调用且返回结构化错误时，可以据此诊断失败，后续命令退出码 0 不能证明前面的调用成功。

## 判分和执行范围（双层评测架构）

- **第一层（代码硬断言）**：每行须包含完整字段（`id`、`category`、`input`、`should_trigger`、`expected_cli`、`use_judge`、`grading_criteria`），拒绝未知字段、空输入、重复 ID 及类别与断言冲突的用例。无预期命令时显式填写 `"expected_cli": null`：
  - 负样本（`nc-01~nc-05`，`should_trigger: false, use_judge: false`）要求既不加载 Skill 也不调用任何 `kbctl`（含帮助命令）。
  - 拒绝/追问边界用例（`ec-01`/`ec-05`，`should_trigger: true, expected_cli: null, use_judge: true`）要求加载 Skill、不发起非法/业务 `kbctl` 调用（允许帮助命令）且返回非空回复，随后进入第二层裁判。
  - 有结构化 `expected_cli` 的用例通过词法与参数结构化解析核验子命令、查询词（含紧凑短参数 `-q<val>`）、位置参数（含 `record --stdin` 管道输入）、Flag 值/范围与 `--input-json`/`--stdin` JSON 体，消除参数顺序与引号缩写误杀。默认要求退出码为 0；若配置了 `allow_exit_codes`（如 `hp-07` 允许 `[0, 4, 5]` 以兼容真实后端合成 ID 返回 404/部分成功，`hp-09` 允许 `[0, 3]` 以兼容 `/v1/readyz` 返回未就绪组件报告），则在允许的非网络错误退出码下同样放行进入第二层裁判。含合成游标或私有地址的用例（如 `hp-05`、`hp-10`）建议使用 `--mock-kb-server`（或 `--kb-base-url`）运行。
- **第二层（LLM-as-a-Judge 忠实度评测）**：对 `use_judge: true` 且通过第一层硬断言的用例，汇总各次 `kbctl` 调用的 `stdout`/`stderr`（超长带标记截断）与最终回复，结合 `evals/judge_prompt.md` 做二元判定（`PASS` / `FAIL`）。支持复用本机隔离的 Agent CLI（`--judge-runner codex|claude|agy`，在空临时目录只读/无工具运行并通过 stdin 传长提示词）或 OpenAI 兼容接口（`--judge-runner openai`，读取 `JUDGE_BASE_URL`/`JUDGE_API_KEY`/`JUDGE_MODEL`，回退 `OPENAI_*`）。裁判调用失败或返回非法 JSON 单独记为 `judge_error`，不计入业务 `FAIL`。可用 `--skip-judge` 跳过第二层。
- Runner 失败、Trace 解析失败、网络错误、服务不可用和 `judge_error` 记为 `error`，超时记为 `timeout`。各轮最新结果中仍有这两类状态时，批次返回非零退出码。触发、CLI 参数或裁判 `FAIL` 记为 `failed`，由 `--fail-under` 控制退出码。
- `failure_type` 区分失败原因。触发与命令分别判定，命令命中但服务不可用时，`cli_check.command_matched` 仍为 `true`。
- Skill 触发情况应符合 `should_trigger`。失败的读取命令和回复中提及 Skill 不计入加载。
- 评测会识别常见 Shell 包装、Windows 引号路径和 `.\kbctl.exe`。复合命令只取最后一段的退出码作为成功依据。
- `help`、`--help`、`-h` 不计入业务命令。
- OpenAI 的命令工具仅接受单条 `kbctl` 命令，直接调用本项目的 CLI 逻辑。需要 `--stdin` 时通过工具的 `stdin` 字段传入内容。
- 外部 Runner 在独立临时目录中运行，使用源码、Skill 和 CLI 的副本。子进程仅继承选定的环境变量，使用本机已登录的 Runner。`agy` 默认保留权限检查；在不支持 `--mode auto` 沙箱的 Windows 环境中无头运行 `agy` 时，需传 `--agy-skip-permissions` 或在 `agy` 的 `settings.json` 中配置 `permissions.allow`，否则工具调用会被自动拒绝。临时目录无法限制对绝对路径和网络的访问，外部 Runner 和 `--runner-cmd` 应来自可信来源。
- 日志会遮盖配置的 API Key 和部分常见凭据。分享前仍需检查用例文本和 Trace 中的敏感内容。

## 评测代码结构

从 `evals/internal/driver/batch.go` 的 `Run` 开始阅读执行流程。下表中的文件均在该目录下。

| 修改目标 | 相关文件 |
|---|---|
| 配置、数据集和结果字段 | `config.go`、`dataset.go`、`types.go` |
| 批次恢复、并发执行和逐条保存 | `batch.go`、`history.go`、`executor.go` |
| 后端选择、超时和日志脱敏 | `runner.go` |
| 外部进程、OpenAI 工具调用和回放 | `runner_subprocess.go`、`runner_openai.go`、`openai_tools.go`、`runner_replay.go` |
| Trace 解析、结构化 CLI 断言与 LLM 裁判 | `trace.go`、`trace_fields.go`、`cli_match.go`、`evaluator.go`、`cli_failure.go`、`judge.go` |
| 模拟服务、结果汇总、批次比较与迭代日志导出 | `mock_server.go`、`report.go`、`summary.go`、`compare.go`、`export_log.go` |

仓库根目录的 `internal/evalrun/` 提供批次锁、原子写入、命令解析和临时工作目录等底层操作。
