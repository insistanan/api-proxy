# api-proxy

<p align="center">简体中文 | <a href="README-en.md">English</a></p>

api-proxy 是一个自托管 LLM API 网关，用来统一接入多模型、调度上游渠道并管理客户端与调用记录。API 与 Vue 管理台打包在同一个 Go 二进制中，单端口运行，无需 Node.js 或独立数据库。

[快速开始](#快速开始) · [API 端点](#核心端点一览) · [开发文档](#开发与文档导航) · [当前版本](VERSION)

## 主要功能

- **统一接入与协议转换**：支持 Claude、OpenAI（Chat / Responses）、Gemini 与图片接口，按上下游能力自动转换协议；Embeddings 和 Decisions 原样透传。
- **渠道调度与高可用**：按分组调度上游渠道，支持故障转移、熔断、并发限制与会话绑定。
- **内容安全与命令审核**：支持敏感内容阻断或可逆脱敏，并可对危险命令启用 AI + 人工审核。
- **可观测与用量手账**：SQLite 记录运行、调用与拦截日志，支持管理台与 `api-proxy logs` 查询；开启用量手账后可查看年度热力图、每日票据与连续森林。
- **客户端与拓展管理**：一站式配置 Claude Code、Codex（GPT 页）、OpenCode、pi-agent 与 DSH（含客户端版本伪装），统一管理 MCP、Skills、受支持的原生插件并阅读本机会话。
- **常用提示词库**：按标签保存、搜索与复制提示词，通过分享码或 JSON 文件分享单条或列表，并预览、去重导入。
- **对话复盘与群聊**：汇总本机历史与网关日志生成复盘与提问画像；开启「主人不在家」后，模型可基于会话摘要参与群聊。

> 说明：内容安全、自动复盘与群聊默认关闭（自动复盘与群聊开启后会发起模型调用）；跨协议不支持的能力会直接报错；模型指纹结果仅供参考。

## 快速开始

任选一种方式启动后，访问 `http://localhost:3000` 并用访问密钥登录。

### Docker 部署（推荐）

先将 [docker-compose.yml](docker-compose.yml) 中的 `PROXY_ACCESS_KEY` 改为自己的密钥，再在同目录执行：

```bash
docker compose up -d
```

### 下载预编译文件

在 [Releases](https://github.com/insistanan/api-proxy/releases) 下载对应平台文件（支持 Linux / macOS / Windows 的 amd64 与 arm64），设置密钥后直接运行：

```bash
export PROXY_ACCESS_KEY="your-secure-key"
./api-proxy-linux-amd64
```

```powershell
$env:PROXY_ACCESS_KEY = 'your-secure-key'
.\api-proxy-windows-amd64.exe
```

### 从源码构建

需要 Go、Node.js、npm 和 make（版本见[技术栈](docs/技术栈.md)，Windows 无 make 的构建方式见[开发说明](docs/开发说明.md#本地开发与构建)）。在仓库根目录执行：

```bash
npm --prefix frontend ci
make build
```

产物输出到 `dist/api-proxy-go`，设置 `PROXY_ACCESS_KEY` 后运行即可。

## 启动设置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `PROXY_ACCESS_KEY` | 内置占位值 | 代理与管理台共用密钥。生产模式拒绝占位值，使用 Compose 时也需手动替换。 |
| `ENABLE_WEB_UI` | `true` | 设为 `false` 时关闭管理台与管理接口，仅保留代理 API 和 `/health`。 |
| `PORT` | `3000` | 监听端口。 |
| `ENV` | `production` | 设为 `development` 时仅监听 `127.0.0.1`。 |
| `LOG_LEVEL` | `info` | 运行日志级别（随附 Compose 文件设为 `warn`）。 |
| `LOG_TO_CONSOLE` | `false` | 是否同时输出运行日志到终端。 |

配置与数据库默认存放在工作目录的 `.config/`。正文采集、超时、请求体上限和 CORS 等运行策略在管理台「设置 → 请求与日志」中配置（旧环境变量仅用于旧版配置缺字段迁移，不会覆盖已有设置）。

## 核心端点一览

| 端点 | 用途 |
|---|---|
| `POST /v1/messages`、`/v1/messages/count_tokens` | Claude Messages（含流式）与 Token 计数 |
| `POST /v1/responses`、`/v1/responses/compact` | OpenAI Responses 与历史压缩 |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | 图片生成、编辑与变换 |
| `POST /v1/embeddings`、`/v1/decisions` | 向量嵌入与决策（原样透传） |
| `GET /v1/models` | 模型目录 |
| `/api/*`、`/admin/*` | 管理接口（可通过 `x-api-key` 传访问密钥） |
| `GET /health` | 公开健康检查 |

## 开发与文档导航

`docs/` 下的详细文档为简体中文：

| 文档 | 内容 |
|---|---|
| [开发说明](docs/开发说明.md) | 本地开发、构建、门禁、发布与森林素材 |
| [运维说明](docs/运维说明.md) | 备份迁移、客户端与拓展、升级回退与排查 |
| [架构说明](docs/架构说明.md) | 模块边界、请求链路与数据归属 |
| [渠道与协议](docs/渠道与协议.md) | 并发控制、协议参数、缓存保活与模型指纹 |
| [内容安全](docs/内容安全.md) | 脱敏还原、命令审核与覆盖边界 |
| [规范与不变量](docs/规范与不变量.md) | 开发约束、测试分层与性能基线 |
| [技术栈](docs/技术栈.md) | 工具链与核心依赖 |
| [AGENTS.md](AGENTS.md) | 仓库目录导航与协作规则 |
| [CHANGELOG.md](CHANGELOG.md) | 版本变更记录 |

## 致谢

感谢所有参与开发、反馈问题与分享经验的贡献者和用户。

- 社区交流：[LINUX DO](https://linux.do/)

## 开源协议

[MIT](LICENSE) © 2025 wangyusong、2026 insistanan
