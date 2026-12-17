# api-proxy

<p align="center">简体中文 | <a href="README-en.md">English</a></p>

api-proxy 是一个自托管的模型网关。把 Claude Code、Codex 等客户端连到同一个地址，就能在管理台切换上游、设置故障转移，也能查到每次请求用了哪个模型、走了哪个渠道。

代理 API 和管理台共用一个端口。一个 Go 程序就能运行，不需要另装 Node.js 或数据库。适合个人或互相信任的小团队使用，没有用户、角色或租户隔离。

[快速开始](#快速开始) · [主要功能](#主要功能) · [启动设置](#启动设置) · [API 端点](#核心端点一览) · [开发与文档](#开发与文档导航) · [版本](VERSION) · [更新记录](CHANGELOG.md)

## 快速开始

### 1. 启动网关

**直接运行。** 从 [Releases](https://github.com/insistanan/api-proxy/releases) 下载对应系统和架构的文件（Linux、macOS、Windows，均提供 amd64 和 arm64）。建议在固定目录启动，配置和数据库默认保存在工作目录的 `.config/`。

```bash
chmod +x ./api-proxy-linux-amd64
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

**Docker Compose。** 在 [docker-compose.yml](docker-compose.yml) 旁的 `.env` 或宿主机环境里设置 `PROXY_ACCESS_KEY` 和独立的 `PROXY_LOGIN_KEY`。缺少任一项，Compose 都会拒绝启动。

```bash
docker compose up -d
```

默认挂载不含 Skills、备忘录附件和客户端目录。使用这些功能前先看[容器持久化](docs/运维说明.md#客户端与拓展)。镜像 `latest` 与 Release 单独发布，见[版本对应关系](docs/开发说明.md#产物与发布)。

**从源码构建。** 准备好 [Go、Node.js、npm 和 make](docs/开发说明.md#环境与工具链)，在仓库根目录执行以下命令。Windows 没有 `make` 时可用 [PowerShell 手动构建](docs/开发说明.md#windows无-make手动构建)。

```bash
npm --prefix frontend ci
make build
./dist/api-proxy-go
```

### 2. 登录管理台

打开 `http://localhost:3000`。直接运行二进制且没有 `.env` 时，程序会创建文件，按页面提示填好两项凭据即可。旧配置已有代理密钥时，先验证原密钥再设置密码。请完成初始化后再分发代理密钥。[重置密码或修改端口](docs/运维说明.md#控制台密码)

| 凭据 | 填在哪里 |
|---|---|
| `PROXY_LOGIN_KEY` | 浏览器登录页 |
| `PROXY_ACCESS_KEY` | 连接网关的客户端 |
| 上游供应商的 Key | 管理台的渠道配置 |

### 3. 发出第一条消息

先按客户端选择入口。下表以网关和客户端在同一台机器为例。远程部署时换成客户端能访问的地址，不要把完整请求路径填进基地址。

| 客户端 | 入口 | 常用基地址 |
|---|---|---|
| Claude Code | Messages | `http://localhost:3000` |
| Codex | Responses | `http://localhost:3000/v1` |
| OpenAI Chat 兼容客户端 | Chat | `http://localhost:3000/v1` |

1. 在对应入口新建渠道，选供应商实际支持的[上游协议](docs/渠道与协议.md#协议兼容边界)，填上游地址和 Key。
2. 把客户端模型名（例如 `demo-chat`）映射到可用的上游模型并保存。要从[模型目录](docs/渠道与协议.md#模型目录与-token-估算)导入，再把分组的模型匹配词设为 `demo-chat`。
3. 在客户端填基地址、代理密钥和刚才的模型名，发一条消息。到「日志 → 模型调用」查看命中的渠道和映射目标。[上游响应模型](docs/管理台使用.md#上游响应模型)与发出的模型名不同时，列表会提示差异。

没有上游 Key 时，可以直接用 `free` 试用[内置免费池](docs/渠道与协议.md#内置免费池)。请求会发给第三方，可用性取决于对方服务。

> **费用**：URL 测速只检查地址是否可达。「快捷测试」会实际调用模型。[模型指纹](docs/渠道与协议.md#模型指纹)默认每 2 小时自动检测，可能产生费用，可在「设置 → 定时任务」关闭。

## 主要功能

- **路由和协议转换**：按分组选择渠道，设置并发、熔断和故障转移。上游协议决定可用的[推理模式](docs/渠道与协议.md#渠道推理模式)。OpenCode V2 的历史签名配置见 [Messages 思考与历史](docs/渠道与协议.md#messages-思考与历史)。
- **上游限流**按地址、协议和密钥分别冷却。最终收到 429 时，客户端可按 `Retry-After` 指定的剩余秒数等待。本地队满或排队超时返回 503。
- **[客户端身份](docs/渠道与协议.md#身份伪装的处理范围)** 可按渠道设置。四种对话入口使用 Antigravity 时都会处理系统指令中的身份声明，并保留 OpenCode 后续的工具和项目指令。引用 Gemini 显式缓存时只调整请求头。
- **查看和保护请求**。在「上下文与轨迹」导出保留的会话轮次。内容安全默认关闭，开启后可阻断敏感内容、在本地可逆脱敏或审核危险命令。IP 规则默认仅检查公网地址，可切换到全部地址。先确认[哪些字段和接口受保护](docs/内容安全.md#防护边界与局限)。
- **核对处置与放行**。拦截记录区分实际动作和配置模式。新的敏感数据和放行摘要会隐藏正文、自定义字段名和工具调用 ID，不同字段的命中仍分开记录。可逆脱敏模式下，响应工具参数中新检出的凭据会被记录并按原值交付。管理台每条记录最多按需查看 16 个不同原值。过期引用无法查看，也不会因查看而续期。精确放行值与通配模式分开管理。旧条目中的 `*` 按字面匹配，升级后请核对[通配规则与回退方式](docs/运维说明.md#升级与回退)。列表关闭时可只保存条目，也可确认启用整个列表。确认期间若设置有变化，需重新核对后再操作。条目保存在本地 `blocked-logs.db`，导出配置不包含它们。同时修改开关和条目时若意外退出，重启会按配置文件的提交状态恢复规则。删除记录会保留放行规则和关联密文。详见[原文查看与保留范围](docs/内容安全.md#拦截记录与原文查看)。
- **管理客户端**：配置 Claude Code、Codex、OpenCode、pi-agent、DSH 和 Antigravity CLI。可安装 `generate-image` 和 `web-research`，也可[迁移 Skills 与 MCP](docs/运维说明.md#官方技能与拓展迁移)。含 MCP 的导出文件包含真实凭据。
- **管理台工具**：[搜索本机资料](docs/管理台使用.md#智能搜索与索引)、整理提示词链和备忘录，或启用用量手账、森林和计时。自动复盘与群聊默认关闭，开启后可能产生费用。网络中断时请先[核对写入结果](docs/管理台使用.md#如何核对写入结果)，避免重复操作。

## 启动设置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `PROXY_ACCESS_KEY` | 空 | 代理 API 专用密钥；可在 UI 首次填写，未配置前拒绝代理请求，生产模式拒绝公开示例值。 |
| `PROXY_LOGIN_KEY` | 空 | 浏览器控制台与管理接口的独立密码；未设置时由 UI 引导创建，已有代理密钥的 API 不受影响。 |
| `ENABLE_WEB_UI` | `true` | 设为 `false` 关闭管理台与管理接口，仅保留代理 API 和 `/health`。 |
| `PORT` | `3000` | 监听端口；改 `.env` 后重启生效。 |
| `ENV` | `production` | 设为 `development` 时仅监听 `127.0.0.1`。 |
| `LOG_LEVEL` | `info` | 运行日志级别（随附 Compose 文件设为 `warn`）。 |
| `LOG_TO_CONSOLE` | `false` | 是否同步输出运行日志到终端。 |
| `GOMEMLIMIT` / `GOGC` | `256MiB` / `50` | Go 运行时软内存上限与 GC 百分比（可在 `.env` 调整或设为 `off`）。 |

运行配置与数据库默认位于工作目录 `.config/`。正文采集、超时、请求体上限与 CORS 等策略在管理台「设置 → 请求与日志」修改（旧环境变量只在旧版缺字段迁移时兜底，不覆盖已有设置）。

## 核心端点一览

| 端点 | 用途 |
|---|---|
| `POST /v1/messages`、`/v1/messages/count_tokens` | Claude Messages（含流式）与本地 Token 估算 |
| `POST /v1/responses`、`/v1/responses/compact` | OpenAI Responses 与历史压缩 |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | 图片生成、编辑与变换 |
| `POST /v1/embeddings`、`/v1/decisions` | 向量嵌入与决策（保持原生协议） |
| `POST /v1/search`、 `POST /v1/search/read` | [联网搜索、能力查询与网页正文读取](docs/渠道与协议.md#联网搜索)。预设与自定义渠道均支持快捷测试和单独配置出站代理。 |
| `GET /v1/models`、`/v1/models/*model` | 模型目录与详情，支持入口筛选 |
| `GET /v1beta/models`、`/v1beta/models/*model` | Gemini 模型目录与详情 |
| `/api/*`、`/admin/*` | 管理接口（经 `x-api-key` 传 `PROXY_LOGIN_KEY`；初始化端点除外） |
| `GET /health` | 公开健康检查 |

## 开发与文档导航

`docs/` 对应当前分支源码，默认分支可能包含尚未发布的改动。使用 Release 二进制时，请对照对应 tag 的文档与变更记录。

首次[参与贡献](docs/开发说明.md#参与贡献)可从下表选择入口。修改管理台设置或渠道协议时，按[跨端改动](docs/开发说明.md#跨端改动)核对前后端；提交前对照[评审清单](docs/代码风格.md#人工与-ai-评审清单)和[提交前检查](docs/开发说明.md#提交前检查)。

| 想做什么 | 看哪里 |
|---|---|
| 管理提示词、备忘录、索引或复盘 | [管理台使用](docs/管理台使用.md) |
| 换机器、回退版本、排查日志缺失 | [运维说明](docs/运维说明.md) |
| 设置故障转移，查协议转换限制 | [渠道与协议](docs/渠道与协议.md) |
| 配置脱敏和命令审批 | [内容安全](docs/内容安全.md) |
| 查请求经过哪些模块、数据存在哪里 | [架构说明](docs/架构说明.md) |
| 本地开发、打包或发版 | [开发说明](docs/开发说明.md) |
| 修改代码或补测试 | [协作约定](AGENTS.md) · [规范与不变量](docs/规范与不变量.md) · [代码风格](docs/代码风格.md) |

## 致谢

感谢所有参与开发、反馈问题与分享经验的贡献者和用户。

- 社区交流：[LINUX DO](https://linux.do/)

## 开源协议

[MIT](LICENSE) © 2025 wangyusong、2026 insistanan
