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
- `evals/run_eval.go`：无头执行各条用例、采集完整 Trace 并执行代码硬断言（Code-based Eval），将逐条结果输出到 `evals/results.jsonl`、原始 Trace 归档到 `evals/traces/<id>.json`，并在终端汇总通过率。
- `evals/run_eval_test.go`：评测脚本解析器与硬断言的单元测试（`go test -v ./evals/...`）。

### 代码硬断言规则

1. **触发校验**：检查结构化 Trace 中是否通过工具调用或读取 `skills/ccnu-kb-cli/SKILL.md` 加载了 Skill，并与 `should_trigger` 比对（纯文本提及不计入触发）。
2. **命令与退出码校验**：
   - 应触发且配置了 `expected_cli_pattern` 的用例：至少一条执行的 CLI 命令匹配正则且退出码为 `0`（自动剥离 `pwsh`/`bash` 外层包装）。
   - 应触发但 `expected_cli_pattern` 为 `null` 的边界用例（如缺少正向查询词或游标）：理想行为为先向用户澄清，若直接执行 `kbctl` 判失败。
   - 不应触发的负样本（`should_trigger: false`）：不得调用 `kbctl`（允许执行非 `kbctl` 命令，如 `go test`）。

### 运行示例

```powershell
# 使用本机 agy 无头运行（--mock-kb-server 可在无真实后端时提供本地模拟服务）
go run ./evals/run_eval.go --runner agy --mock-kb-server

# 使用本机 codex 抽跑部分用例冒烟
go run ./evals/run_eval.go --runner codex --mock-kb-server --only hp-01,ec-01,nc-01

# 使用 OpenAI 兼容接口并发评测
$env:OPENAI_API_KEY="sk-..."
$env:OPENAI_BASE_URL="https://api.openai.com/v1"
go run ./evals/run_eval.go --runner openai --model gpt-4o-mini --mock-kb-server --concurrency 4

# 回放已保存的 traces 复算评测指标（不重复调用模型）
go run ./evals/run_eval.go --runner replay --traces-dir evals/traces
```

### 常用参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--runner` | `auto` | 执行后端：`auto` \| `agy` \| `codex` \| `claude` \| `openai` \| `custom` \| `replay` |
| `--runner-cmd` | 空 | `--runner custom` 时的命令模板（使用 `{prompt}` 占位符） |
| `--mock-kb-server` | `false` | 启动内置模拟 `ccnu-kb-service` 并注入 `CCNU_KB_BASE_URL` |
| `--dataset` | `evals/dataset.jsonl` | 评测数据集路径 |
| `--output` | `evals/results.jsonl` | 评测结果输出路径 |
| `--traces-dir` | `evals/traces` | 原始 Trace 保存目录（`replay` 模式下作为读取目录） |
| `--only` | 空 | 仅运行指定用例 ID（逗号分隔，如 `hp-01,ec-01,nc-01`） |
| `--model` | 空 | 覆盖无头后端使用的模型名称 |
| `--concurrency` | `1` | 并发执行用例数 |
| `--timeout` | `2m` | 单条用例超时时间 |
| `--fail-under` | `0` | 总通过率（%）低于该阈值时返回非 0 退出码（便于 CI 门禁） |
