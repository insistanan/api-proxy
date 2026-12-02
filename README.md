# api-proxy

api-proxy（v3.3.0 前叫 claude-proxy）是自托管 LLM API 网关。API 和 Vue 管理台共用一个 Go 二进制和端口，无需 Node.js 或独立数据库服务。

[English](README-en.md) · [当前版本](VERSION) · `docs/` 下的详细文档使用中文

- **接入模型**：对话和图片请求可按上下游能力转换协议，无法表达的内容会报错；Embeddings 和 Decisions 原样透传。
- **管理渠道**：按组调度，支持故障转移、熔断和会话绑定。
- **保护内容**：默认关闭。开启后可阻断或可逆脱敏；危险命令也可交给 AI 和人工审核。
- **查看用量**：运行、调用和拦截记录存在 SQLite，可在管理台查看；`api-proxy logs` 可查调用记录。模型指纹结果仅供参考。开启用量手账后，可查看年度热力图、每日票据和森林。
- **配置客户端**：支持 Claude Code、Codex（GPT 页）、OpenCode、pi-agent 和 DSH，也可设置客户端伪装版本。Skills 可检查更新、分发、备份和翻译；MCP 只读发现各客户端配置。

## 快速开始

选一种方式启动，然后打开 `http://localhost:3000`，用访问密钥登录。

### 方式一：Docker 部署（推荐）

先把 [docker-compose.yml](docker-compose.yml) 里的 `PROXY_ACCESS_KEY` 换成自己的密钥，再在同目录执行：

```bash
docker compose up -d
```

### 方式二：从 GitHub Releases 下载预编译文件

到 [Releases](https://github.com/insistanan/api-proxy/releases) 下载与你的系统和架构匹配的文件（Linux、macOS、Windows 均有 amd64 和 arm64）。例如：

```bash
export PROXY_ACCESS_KEY="your-secure-key"
./api-proxy-linux-amd64
```

```powershell
$env:PROXY_ACCESS_KEY = 'your-secure-key'
.\api-proxy-windows-amd64.exe
```

### 方式三：从源码编译构建

准备 Go、Node.js、npm 和 make（[版本来源](docs/技术栈.md)；[Windows PowerShell 构建](docs/开发说明.md#常用命令)），在仓库根目录执行：

```bash
npm --prefix frontend ci
make build
```

产物在 `dist/api-proxy-go`。设置访问密钥后运行该文件。

## 启动设置

| 环境变量 | 程序默认值 | 用途 |
|---|---|---|
| `PROXY_ACCESS_KEY` | 内置占位值 | 代理和管理台共用。生产模式拒绝内置占位值；Compose 的占位值也要主动替换。 |
| `ENABLE_WEB_UI` | `true` | `false` 关闭管理台和管理接口，保留代理 API 和健康检查。 |
| `PORT` | `3000` | 监听端口。 |
| `ENV` | `production` | `development` 只监听 `127.0.0.1`。 |
| `LOG_LEVEL` | `info` | 运行日志级别；随附的 Compose 文件设为 `warn`。 |
| `LOG_TO_CONSOLE` | `false` | 是否同时在终端输出运行日志。 |

配置和数据库默认存在工作目录的 `.config/`。「设置 → 请求与日志」管理正文采集、超时、请求体大小和 CORS；已保存的设置优先于对应的旧环境变量。更改日志库路径或指标持久化开关后需重启。

## 核心端点一览

| 端点 | 用途 |
|---|---|
| `POST /v1/messages`、`/v1/messages/count_tokens` | Claude Messages（含流式响应）与 Token 计数 |
| `POST /v1/responses`、`/v1/responses/compact` | OpenAI Responses 与历史压缩 |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | 生成、编辑或变换图片 |
| `POST /v1/embeddings`、`/v1/decisions` | 向量嵌入与决策透传 |
| `GET /v1/models` | 模型目录 |
| `/api/*`、`/admin/*` | 管理接口，可用 `x-api-key` 传访问密钥 |
| `GET /health` | 公开健康检查，供容器和负载均衡器使用 |

## 开发与文档导航

| 文档 | 什么时候看 |
|---|---|
| [项目介绍](docs/项目介绍.md) | 了解现有功能、适用人群，或向社区分享项目 |
| [开发说明](docs/开发说明.md) | 本地开发、排查、从源码构建镜像、发布 |
| [架构说明](docs/架构说明.md) | 请求怎么走、渠道怎么选、失败怎么处理、数据存在哪 |
| [规范与不变量](docs/规范与不变量.md) | 改代码时要遵守的规则 |
| [技术栈](docs/技术栈.md) | 工具和依赖版本 |
| [个人森林与用量手账](docs/个人森林与用量手账方案.md) | 用量怎么算，树怎么长，专注和休息怎么记 |
| [前端设计系统与主题](docs/前端设计系统与主题.md) | 切换外观、维护组件和主题 |
| [AGENTS.md](AGENTS.md) | 仓库导航和项目规则 |
| [CHANGELOG.md](CHANGELOG.md) | 版本变更 |

## 致谢

感谢所有参与开发、反馈问题和分享使用经验的贡献者与用户。

- 社区交流：[LINUX DO](https://linux.do/)

## 开源协议

[MIT](LICENSE) © 2025 wangyusong、2026 insistanan
