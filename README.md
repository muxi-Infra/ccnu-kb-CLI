# ccnu-kb-CLI (`kbctl`)

面向 **AI Agent** 调用的无状态、单次命令式 Go CLI，对接 `ccnu-kb-service` (`v0.2.0`) 的只读检索与记录读取接口。

## 快速构建与测试

```bash
go test -v ./...
go build -o kbctl .
```

Windows PowerShell 下编译：

```powershell
go build -o kbctl.exe .
```

## 全局参数与环境变量

优先级：**命令行 Flag > 环境变量 > 默认值**。

| Flag | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `--base-url` | `CCNU_KB_BASE_URL` | `http://localhost:8000` | `ccnu-kb-service` 服务地址 |
| `--timeout` | `CCNU_KB_TIMEOUT` | `15s` | 单次 HTTP 请求超时 |
| `--format` | `CCNU_KB_FORMAT` | `json` | `json`（默认，面向 Agent）或 `text`（人读） |
| `--pretty` | — | `false` | 缩进美化 JSON 输出 |
| `--request-id` | — | 空 | 透传 `X-Request-ID` |
| `--verbose` | — | `false` | 向 `stderr` 打印耗时与状态码 |

## 子命令示例

```bash
# 服务信息与探针
kbctl info
kbctl health
kbctl ready

# 混合检索（默认紧凑 JSON 输出到 stdout）
kbctl search "跨学院转专业怎么申请" --all 转专业 --any 报名,申请 --page-size 5
kbctl search --input-json '{"q":"转专业","pools":["core"],"page_size":5}'

# 读取单条完整记录（支持按字符分段截断，保护上下文窗口）
kbctl record DOC-004049c93f0b2308 --max-chars 4000 --offset-chars 0

# 并发批量读取元信息（单条 404 不影响其余记录，部分成功返回退出码 5）
kbctl record DOC-1 DOC-2 --meta-only --concurrency 4
```

## 退出码约定

| 退出码 | 含义 |
|---|---|
| `0` | 完全成功 |
| `1` | 通用/服务端内部错误 |
| `2` | 参数或游标错误（本地校验、HTTP 400/422） |
| `3` | 服务/网络不可用（连接超时、HTTP 503、`/v1/readyz` 未就绪） |
| `4` | 记录不存在或无权访问（HTTP 404） |
| `5` | 批量读取部分成功（至少 1 条成功且至少 1 条失败） |

## Skill 与 CLI 自动化评测（Evals）

仓库在 `evals/` 目录下提供了面向 `ccnu-kb-cli` Skill 与 `kbctl` CLI 的初始评测数据集和无头自动化评测脚本：

- `evals/dataset.jsonl`：20 条合成评测用例（10 条 `happy_path`、5 条 `edge_case`、5 条 `negative_case`），包含 `id`、`category`、`input`、`should_trigger`、`expected_cli_pattern` 字段。
- `evals/run_eval.go` 是命令行入口。可以用 `go run ./evals` 或 `go run ./evals/run_eval.go` 启动，两个入口接受相同参数。用 `go test -v ./evals/...` 运行全部离线评测测试。

### 评测代码结构

从 `evals/internal/driver/batch.go` 的 `Run` 开始阅读执行流程。下表中的文件均在该目录下。

| 修改目标 | 相关文件 |
|---|---|
| 配置、数据集和结果字段 | `config.go`、`dataset.go`、`types.go` |
| 批次恢复、并发执行和逐条保存 | `batch.go`、`executor.go` |
| 后端选择、超时和日志脱敏 | `runner.go` |
| 外部进程、OpenAI 工具调用和回放 | `runner_subprocess.go`、`runner_openai.go`、`openai_tools.go`、`runner_replay.go` |
| Trace 解析与判分 | `trace.go`、`trace_fields.go`、`evaluator.go` |
| 模拟服务与结果汇总 | `mock_server.go`、`report.go` |

仓库根目录的 `internal/evalrun/` 提供批次锁、原子写入、命令解析和临时工作目录等底层操作。

### 判分和执行范围

- Runner 非零退出、空记录、损坏的 JSON、请求失败或超时会标记为 `error` 或 `timeout`，批次返回非零退出码。正常执行但断言未通过的用例标记为 `failed`，由 `--fail-under` 控制退出码。
- Skill 触发情况应符合 `should_trigger`。失败的读取命令和回复中提及 Skill 不计入加载。
- 有预期正则的用例需要匹配实际执行的 `kbctl` 命令并取得退出码 0。评测会识别常见 Shell 包装、Windows 引号路径和 `.\kbctl.exe`。复合命令只取最后一段的退出码作为成功依据。
- 负样本不得调用 `kbctl`。应触发但正则为 `null` 的澄清用例还需有非空回复，脚本不判断回复的语义。
- OpenAI 的命令工具仅接受单条 `kbctl` 命令，直接调用本项目的 CLI 逻辑。需要 `--stdin` 时通过工具的 `stdin` 字段传入内容。
- 外部 Runner 在独立临时目录中运行，使用源码、Skill 和 CLI 的副本。子进程仅继承选定的环境变量，使用本机已登录的 Runner。`agy` 默认保留权限检查。临时目录无法限制对绝对路径和网络的访问，外部 Runner 和 `--runner-cmd` 应来自可信来源。
- `--mock-kb-server` 让评测提供的 `kbctl` 在校验参数后固定请求本地 Mock，保留模型生成的原始命令用于判分。它只作用于这个 CLI，模型请求、其他程序或直接 HTTP 请求仍可能访问网络。
- 日志会遮盖配置的 API Key 和部分常见凭据。分享前仍需检查用例文本和 Trace 中的敏感内容。

### 批次和断点续跑

每次运行创建 `evals/runs/<run-id>/`。可指定 `--run-id`，省略时使用 UTC 时间和 Runner 名。已有批次需要显式传入 `--resume`，同一批次仅允许一个写入进程。

- `config.json` 保存运行设置、用例 ID、数据集和 Skill 摘要以及可获取的 Git 提交号。回放不依赖原来的代码版本。
- `traces/<id>.json` 保存单条 Trace。`results.jsonl` 在每条用例完成时追加并同步到磁盘，正常结束后按数据集顺序整理。`summary.json` 保存完成批次的状态计数和总通过率。
- 按 Ctrl+C 可停止。使用相同运行参数和批次 ID 加上 `--resume` 继续，允许调整并发数与通过率门槛。已判定的 `passed` 和 `failed` 保留，未完成、`error` 和 `timeout` 的用例重新执行。配置不匹配时请使用新批次。
- 续跑以批次内的 `results.jsonl` 为准。写入中断留下的末尾残行会被忽略，已提交的行损坏则报错。显式指定的额外导出路径会覆盖原文件。

### 运行示例

```powershell
# 使用本机 agy 无头运行（--mock-kb-server 可在无真实后端时提供本地模拟服务）
go run ./evals/run_eval.go --runner agy --mock-kb-server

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

### 常用参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--runner` | `auto` | 执行后端：`auto` \| `agy` \| `codex` \| `claude` \| `openai` \| `custom` \| `replay` |
| `--runner-cmd` | 空 | `--runner custom` 时的命令模板（使用 `{prompt}` 占位符） |
| `--mock-kb-server` | `false` | 评测提供的 `kbctl` 固定请求内置模拟服务 |
| `--dataset` | `evals/dataset.jsonl` | 评测数据集路径 |
| `--runs-dir` | `evals/runs` | 批次归档根目录 |
| `--run-id` | 自动生成 | 使用字母、数字、下划线、连字符和非首尾的点 |
| `--resume` | `false` | 配合 `--run-id` 继续运行 |
| `--output` | 空 | 结束时额外导出结果 JSONL |
| `--traces-dir` | 空 | 回放时作为输入目录，默认读 `evals/traces`。其他模式下额外导出 Trace |
| `--only` | 空 | 仅运行指定用例 ID（逗号分隔，如 `hp-01,ec-01,nc-01`） |
| `--model` | 空 | 覆盖无头后端使用的模型名称 |
| `--concurrency` | `1` | 并发执行用例数 |
| `--timeout` | `2m` | 单条用例超时时间 |
| `--fail-under` | `0` | 总通过率（%）低于该阈值时返回非 0 退出码（便于 CI 门禁） |
