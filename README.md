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
