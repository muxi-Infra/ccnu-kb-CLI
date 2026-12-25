# ccnu-kb-CLI (`kbctl`)

面向 **AI Agent** 调用的无状态、单次命令式 Go CLI，对接 `ccnu-kb-service` (`v0.2.0`) 的只读检索与记录读取接口。默认向 `stdout` 输出单行紧凑 JSON，向 `stderr` 输出结构化错误 JSON。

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
| `--verbose` | — | `false` | 向 `stderr` 打印耗时与 HTTP 状态码 |

## 子命令与参数说明

| 子命令 | 接口 | 用途 |
|---|---|---|
| `kbctl info` | `GET /` | 查看服务元信息（`version`、`app_mode`、`openapi`） |
| `kbctl health` | `GET /v1/healthz` | 存活探针，检查进程是否存活 |
| `kbctl ready` | `GET /v1/readyz` | 就绪探针，检查 PG / ES / Qdrant / MinIO / 交付目录（未就绪时详情在 `stdout`，`stderr` 静默，退出码 `3`） |
| `kbctl search [query]` | `POST /v1/search` | 混合检索（自然语言 + 关键词 + 过滤条件） |
| `kbctl record <id...>` | `GET /v1/records/{id}` | 读取单条或并发批量读取记录元信息/正文 |

### `kbctl search [query]`

| 参数 | 说明 |
|---|---|
| `[query]` / `-q`, `--query` | 自然语言查询词（位置参数与 `-q` 不能同时使用） |
| `--all` | 必须全部包含的关键词（逗号分隔或重复传参） |
| `--any` | 包含任意一个的关键词 |
| `--exclude` | 排除关键词（不可单独使用，否则返回退出码 `2`） |
| `--phrase` | 精确短语匹配 |
| `--pool` | 检索池，默认 `core`，可选 `core` / `academic` / `news_archive` / `publicity` |
| `--doc-type` | 文档类型，常见 `notice` / `policy` / `guide` / `publicity` / `seminar` |
| `--audience` | 面向群体，需传**中文**（如 `本科生` / `研究生`，勿传英文） |
| `--authority-min` | 权威等级上限（`1`..`3`，`1` 最高） |
| `--page-size` | 每页条数（`1`..`50`，默认 `10`） |
| `--cursor` | 游标翻页（需与上一页查询条件完全一致） |
| `--input-json` | 直接传入检索请求 JSON（与常规 Flag、`--stdin` 互斥） |
| `--stdin` | 从标准输入读取检索 JSON（PowerShell 传复杂 JSON 推荐用此方式避免引号转义） |

> 服务端对未知的 `--pool` / `--doc-type` / `--audience` 不会报参数错误，而是静默返回空结果（退出码 `0`）。

### `kbctl record <id...>`

| 参数 | 说明 |
|---|---|
| `--meta-only` | 仅返回元信息（与 `--max-chars` / `--offset-chars` 同传时以 `--meta-only` 为准） |
| `--max-chars` | 正文最大返回字符数（Unicode rune 安全；`0` 表示不截断） |
| `--offset-chars` | 正文起始字符偏移量，配合响应 `_cli` 字段分段续读 |
| `--concurrency` | 批量读取并发数（`1`..`10`，默认 `4`） |
| `--stdin` | 按行从标准输入读取 ID（可与位置参数合并，且强制使用批量输出结构） |

> 单条读取时 `data` 直接为 `RecordView`；传入多个 ID 或 `--stdin` 时切换为批量结构（`total` / `succeeded` / `failed` / `results`），无论部分失败还是全部失败，`stderr` 均静默，逐项错误位于 `stdout` 的 `data.results` 中。

## 使用示例

```bash
# 服务信息与探针
kbctl info
kbctl health
kbctl ready

# 混合检索（默认紧凑 JSON 输出到 stdout）
kbctl search "跨学院转专业怎么申请" --all 转专业 --any 报名,申请 --page-size 5
kbctl search --input-json '{"q":"转专业","pools":["core"],"page_size":5}'

# 读取单条完整记录（按字符分段截断，保护上下文窗口）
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
| `5` | 批量读取部分成功（至少 1 条成功且至少 1 条失败；详情在 `stdout`，`stderr` 静默） |

## 评测（Evals）

`evals/` 目录提供了面向 `ccnu-kb-cli` Skill 与 `kbctl` CLI 的数据集和自动化评测脚本。运行离线评测测试：

```bash
go test -v ./evals/...
```

评测架构、运行参数、批次管理与模型对比说明见 [evals/README.md](evals/README.md)。
