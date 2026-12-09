---
name: ccnu-kb-cli
description: >-
  Use this skill whenever querying HuaZhong Normal University (CCNU / 华中师范大学)
  knowledge base policies, notices, regulations, academic rules, or campus
  documents via the `kbctl` CLI (`ccnu-kb-service`), or when executing,
  troubleshooting, or parsing `kbctl` commands (`search`, `record`, `info`,
  `health`, `ready`).
---

# CCNU Knowledge Base CLI (`kbctl`) Skill

`kbctl` 是对接 `ccnu-kb-service` 只读检索与记录读取接口的无状态命令行工具。默认向 `stdout` 输出单行紧凑 JSON，向 `stderr` 输出结构化错误 JSON。

## 1. 调用约定与全局参数

直接通过 `PATH` 调用 `kbctl`（若提示命令不存在，请告知用户将 `kbctl` 可执行文件加入系统 `PATH`）。

全局参数与环境变量（优先级：`Flag > 环境变量 > 默认值`）：
- `--base-url` / `CCNU_KB_BASE_URL`：服务地址（默认 `http://localhost:8000`）
- `--timeout` / `CCNU_KB_TIMEOUT`：单次请求超时（默认 `15s`）
- `--format` / `CCNU_KB_FORMAT`：`json`（默认，Agent 调用保持 `json`）或 `text`（仅用于人工终端展示）
- `--pretty`：缩进 JSON（Agent 调用默认关闭以节省 Token）
- `--request-id`：自定义 `X-Request-ID`
- `--verbose`：向 `stderr` 打印 HTTP 状态码与耗时

---

## 2. 推荐检索与阅读工作流（渐进式披露，保护上下文窗口）

为兼具召回准确率与 Token 效率，按以下顺序调用 `kbctl`：

### 第一步：混合检索（`kbctl search`）
同时结合**自然语言查询**与**关键词约束**缩小候选集：
```bash
kbctl search "跨学院转专业怎么申请" --all 转专业 --any 报名,申请 --page-size 10
```
- 若追求校级权威文件，附加 `--authority-min 1`（`1`-`3`，`1` 最高）。
- **校验约束**：必须至少提供位置参数 `[query]`（或 `-q`）与正向关键词（`--all` / `--any` / `--phrase`）中的一项；**仅传 `--exclude` 会触发退出码 `2`**。
- **互斥约束**：
  - 位置参数 `[query]` 与 `-q/--query` 不能同时使用。
  - `--input-json`、`--stdin`、常规检索 Flag 三种传参方式互斥（在 PowerShell 中传复杂 JSON 推荐用 `--stdin` 管道输入以避免引号转义问题）。
- **游标翻页**：若响应 `data.next_cursor` 非空且需翻页，传入 `--cursor "<next_cursor>"`，并**保持与上一页完全一致的查询条件**。

### 第二步：批量筛选元信息（`kbctl record ... --meta-only`）
对检索命中的多个候选 `id` 先并发拉取元信息，不拉取长正文：
```bash
kbctl record DOC-1 DOC-2 DOC-3 --meta-only --concurrency 4
```
重点检查返回字段：
- `summary`、`key_facts`、`published_date`、`authority_tier`、`doc_type_refined`
- **版本链时效性**（`relations.latest_in_series_doc_id`）：若该字段非空且不等于当前 `id`，说明当前文档不是最新版，**应继续读取 `latest_in_series_doc_id` 指向的最新记录**。
- **父子与孤儿附件**（`relations.parent` / `relations.orphan`）：
  - 若 `relations.orphan == true`：该记录是缺失父通知的独立附件，引用时必须提示背景缺失风险或降级使用。
  - 若 `relations.parent` 非空：必要时补读 `relations.parent.id` 获取发布上下文与生效时间。
- **附件深读**（`attachments`）：若附件条目满足 `has_text: true` 且 `record_id` 非空，可通过 `kbctl record <record_id>` 读取附件解析正文。

### 第三步：按字符分段读取正文（`kbctl record`）
定位到目标记录后，使用字符级（Unicode rune 安全）切片分段读取正文，避免一次性灌入超长文档：
```bash
kbctl record DOC-004049c93f0b2308 --max-chars 4000 --offset-chars 0
```
根据响应中的 `_cli` 元数据判断是否继续翻段：
- `_cli.content_total_chars`：正文总字符数
- `_cli.content_offset_chars`：当前起始偏移
- `_cli.content_returned_chars`：本次返回字符数
- `_cli.content_truncated`：若为 `true`，下一段将 `--offset-chars` 设为 `content_offset_chars + content_returned_chars` 继续读取。

---

## 3. 子命令速查

| 子命令 | 用途 | 关键参数与说明 |
|---|---|---|
| `kbctl info` | 服务元信息 (`GET /`) | 查看 `version`、`app_mode`、`openapi` |
| `kbctl health` | 存活探针 (`GET /v1/healthz`) | 检查进程是否存活 |
| `kbctl ready` | 就绪探针 (`GET /v1/readyz`) | 检查 PG / ES / Qdrant / MinIO / 交付目录；未就绪时 `stdout` 输出各组件检查详情并返回退出码 `3` |
| `kbctl search [query]` | 混合检索 (`POST /v1/search`) | `-q/--query`, `--all`, `--any`, `--exclude`, `--phrase`, `--pool` (默认 `core`), `--doc-type`, `--audience`, `--authority-min` (`1`..`3`), `--page-size` (`1`..`50`, 默认 `10`), `--cursor`, `--input-json`, `--stdin` |
| `kbctl record <id...>` | 单条/批量读记录 (`GET /v1/records/{id}`) | `--meta-only`, `--max-chars` (`0` 不截断), `--offset-chars`, `--concurrency` (`1`..`10`, 默认 `4`), `--stdin`（按行读 ID，强制走批量输出结构） |

### 复杂检索 JSON 示例（`--input-json` / `--stdin`）
```json
{
  "q": "跨学院转专业申请条件",
  "keywords": {
    "all": ["转专业"],
    "any": ["报名", "申请"],
    "exclude": ["博士"],
    "phrases": ["跨学院"]
  },
  "pools": ["core"],
  "doc_types": ["notice"],
  "audiences": ["undergraduate"],
  "authority_min": 1,
  "page_size": 5
}
```

---

## 4. 输出结构与退出码处理

### 标准输出信封（`stdout`）
```json
{"ok":true,"command":"search","request_id":"...","data":{...}}
```
- **注意单条与批量 `record` 的 `data` 差异**：
  - 单条（且未传 `--stdin`）：`data` 直接为单条 `RecordView`（含 `_cli`）。
  - 多条（或使用了 `--stdin`）：`data` 为 `{"total":N,"succeeded":S,"failed":F,"results":[{"id":"...","ok":true,"record":{...}}, {"id":"...","ok":false,"error":{...}}]}`，顶层 `ok` 在 `failed > 0` 时为 `false`。

### 错误信封（`stderr`）与退出码策略

| 退出码 | 错误类型 | Agent 处理策略 |
|---|---|---|
| `0` | 完全成功 | 正常解析 `stdout` JSON 中的 `data`。 |
| `1` | 通用/服务端内部错误 (`internal_error`) | 查看 `stderr` 的 `error.message` 与 `request_id`；避免盲目死循环重试。 |
| `2` | 参数或游标错误 (`validation_error`, HTTP 400/422) | 检查参数互斥/取值范围；若 `error.code == "invalid_cursor"`，去掉 `--cursor` 重新检索或确保翻页参数与上一页完全一致。 |
| `3` | 服务或依赖不可用 (`network_error` / `dependency_unavailable`, HTTP 503) | 执行 `kbctl ready` 查看具体故障组件，确认 `--base-url` / `CCNU_KB_BASE_URL` 可达性或调大 `--timeout`。 |
| `4` | 记录不存在或不可见 (`not_found`, HTTP 404) | 核对 `doc_id` 是否拼写正确，或通过 `kbctl info` 检查服务端 `app_mode` 可见性限制。 |
| `5` | 批量读取部分成功 | **不要丢弃 `stdout`**：此时 `stderr` 静默，直接解析 `stdout` 中的 `data.results`，消费 `ok: true` 的记录并按项处理 `ok: false` 的错误。 |