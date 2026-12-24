# api-proxy

<p align="center">简体中文 | <a href="README-en.md">English</a></p>

api-proxy 是一个自托管的模型网关。把 Claude Code、Codex 等客户端连到同一个地址，就能在管理台切换上游、设置故障转移，或追踪一次请求用了哪个渠道和模型。

一个 Go 程序在同一端口提供代理 API 和管理台，无需另装 Node.js 或数据库。网关没有用户、角色或租户隔离，适合个人或互相信任的小团队。

[快速开始](#快速开始) · [主要功能](#主要功能) · [启动设置](#启动设置) · [API 端点](#核心端点一览) · [文档总目录](docs/README.md) · [版本](VERSION) · [更新记录](CHANGELOG.md)

## 快速开始

### 1. 启动网关

> **启动前先确认访问范围。** 默认生产模式监听所有网络接口，请限制端口访问并在分发代理密钥前完成初始化。网关会将可读的、符合条件的[本机会话](docs/功能/复盘与群聊.md#对话复盘与用户画像)存入 `insights.db`，即使请求正文采集、自动复盘和群聊都已关闭。如需避免收录，请限制运行账户的读取权限，容器部署时不要挂载客户端历史目录。

以下三种方式任选一种。配置和数据库默认保存在工作目录的 `.config/`，建议每次从同一目录启动。

**直接运行二进制文件**

从 [Releases](https://github.com/insistanan/api-proxy/releases) 下载对应系统和架构的文件。Linux、macOS 和 Windows 均提供 amd64 与 arm64 版本。以下示例使用 amd64，分别在 Linux 和 Windows PowerShell 中运行。

```bash
chmod +x ./api-proxy-linux-amd64
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

**Docker Compose**

在 [docker-compose.yml](docker-compose.yml) 旁的 `.env` 或宿主机环境中设置 `PROXY_ACCESS_KEY` 和独立的 `PROXY_LOGIN_KEY`。缺少任一项，Compose 都会拒绝启动。

```bash
docker compose up -d
```

默认挂载不含 Skills、备忘录附件和客户端目录。使用前先看[容器持久化](docs/指南/运维说明.md#客户端与拓展)。`latest` 镜像与 Release [单独发布](docs/开发/开发说明.md#产物与发布)。

**从源码构建**

准备好 [Go、Node.js、npm 和 make](docs/开发/开发说明.md#环境与工具链)，在仓库根目录执行以下命令。Windows 没有 `make` 时可用 [PowerShell 手动构建](docs/开发/开发说明.md#windows无-make手动构建)。

```bash
npm --prefix frontend ci
make build
./dist/api-proxy-go
```

### 2. 登录管理台

在网关所在电脑打开 `http://localhost:3000`。直接运行时，程序找不到 `.env` 就会创建该文件。按页面提示补齐凭据。若已有其中一项，先验证原值再设置另一项。请为代理密钥和管理台密码设置不同的值。需要[重置密码或修改端口](docs/指南/运维说明.md#控制台密码)时，先确认哪份配置生效。

| 凭据 | 填在哪里 |
| --- | --- |
| `PROXY_LOGIN_KEY` | 管理台登录页 |
| `PROXY_ACCESS_KEY` | 连接网关的客户端 |
| 上游供应商的 Key | 管理台的渠道配置 |

### 3. 发出第一条消息

按客户端选择入口。下表假定客户端与网关在同一台机器。远程部署时换成客户端能访问的主机地址，基地址中不要加完整请求路径。

| 客户端 | 入口 | 常用基地址 |
| --- | --- | --- |
| Claude Code | Messages | `http://localhost:3000` |
| Codex | Responses | `http://localhost:3000/v1` |
| OpenAI Chat 兼容客户端 | Chat | `http://localhost:3000/v1` |

没有供应商 Key 时，可在客户端填入基地址和代理密钥，用模型名 `free` 试用[内置免费池](docs/功能/渠道与协议.md#内置免费池)。请求会发给第三方。Kilo 目录同步和模型调用跟随系统手动代理，独立于网关全局代理。

使用自己的上游时，可以先配置一个示例别名 `demo-chat`。

1. 在对应入口新建渠道，选择供应商支持的[上游协议](docs/功能/渠道与协议.md#协议兼容边界)，填写上游地址和 Key。
2. 把渠道放入匹配词为 `demo-chat` 的自定义分组。匹配词会出现在[模型目录](docs/功能/渠道与协议.md#模型目录与-token-估算)中。
3. 将渠道默认模型留空，把 `demo-chat` 映射到供应商的实际模型名。网关先[选组和选渠](docs/功能/渠道与协议.md#渠道池状态选渠优先级与临时促销)，再依次取渠道默认模型、匹配的映射或客户端原名。兜底渠道也遵循这个顺序。
4. 在客户端填入基地址、代理密钥和 `demo-chat`，发一条消息。到「运行观测 → 日志 → 模型调用」核对渠道、映射目标和[上游响应模型](docs/功能/会话与观测.md#上游响应模型)。

> **费用提醒**　URL 测速只检查连通性，快捷测试会调用模型。[模型指纹](docs/功能/渠道与协议.md#模型指纹)默认每 2 小时自动采样，可能计费，可在「设置 → 定时任务」关闭。通过 API 修改时，请先读取[完整定时表单](docs/功能/渠道与协议.md#定时任务)再提交。

## 主要功能

| 任务 | 从这里开始 |
| --- | --- |
| 调整路由 | [渠道与协议](docs/功能/渠道与协议.md)涵盖映射、促销、推理模式、图片处理与免费模型排序。旧渠道的 `compatibility` 在加载时按入口转换为[明确的客户端身份](docs/功能/渠道与协议.md#身份伪装的处理范围)。调用 `POST /api/upstream/models` 时须传 `channelType`，`PUT /api/settings/client-disguise` 用 `protocol` 和 `identity` 指定身份。渠道页从网关读取开关和身份，显示「未知」时请刷新后再操作。分组排序保存结果不明时先重新读取，读取失败不会重发保存。在「客户端伪装」中开启或关闭版本自动同步，[定时任务](docs/功能/渠道与协议.md#定时任务)只调整同步间隔。遇到限流可查[并发、冷却与故障转移](docs/功能/渠道与协议.md#并发控制与故障转移)。 |
| 追踪请求 | [按对话固定源渠道](docs/功能/会话与观测.md#网关对话与固定路由)、[按错误类型排查断流、超时和上游拒绝](docs/功能/会话与观测.md#判断一次尝试为什么失败)、导出轨迹或用 [CLI 离线查日志](docs/功能/会话与观测.md#命令行查询工具api-proxy-logs)。 |
| 阅读本机会话 | 在「运行观测 → 对话」跨五类客户端搜索，按项目筛选，用[对话目录](docs/功能/客户端与拓展.md#本机会话阅读器)定位用户输入或在会话内查找原文。删除前可预览目标，确认删除后无法撤销。 |
| 管理敏感信息 | [内容安全](docs/功能/内容安全.md)默认关闭。启用前先核对防护范围、可逆脱敏、放行规则与命令审核。脱敏模式下，响应工具参数中新检出的凭据会记录命中并按原值交付。 |
| 编排本机智能体 | 在[画布](docs/功能/智能体编排.md)连接工作区、智能体与任务，或在线登记当前 OpenCode 输入。原生多步接力支持直接用自然语言描述分工（也可直接提交 JSON 计划），可跨客户端分步指定模型和思考等级、复用会话并查看直接依赖的交付。受管执行已接入同机同用户的 OpenCode 2.x、Codex（`codex app-server --stdio`）、Claude Code（`stream-json`）与 Pi（`pi --mode rpc`），需为目标客户端启用内置 Skill 4.5.0。受管 Claude Code 使用 SDK MCP 登记和交付，不依赖临时文件或 Shell 授权；其余客户端使用 Python 3.10+。可在编排页按需开启 OpenCode 单目标自然语言接力、受管任务自动恢复与本条图片共享。新会话可省略模型，由目标客户端解析默认模型；派发前核对实际配置，不支持指定等级时停止。模型只作为任务起始配置，允许会话中人工换模与补充对话；可从对话或运行监控追加有前置依赖的任务。点击任务查看本机会话，运行中可排队补充消息和附件，决策回答接回原任务。本机会话列表和阅读器每 10 秒自动刷新。dsh 仅提供检测。任务可能修改文件并产生费用，自动继续默认关闭，不自动换模或降档。升级前请先[备份并归档 v2 运行库](docs/指南/运维说明.md#智能体编排运行库归档)。 |
| 管理客户端和资料 | [客户端与拓展](docs/功能/客户端与拓展.md)支持六类客户端配置、MCP、插件和 Skills。Claude Code 可配置跳过登录与首次引导。首次保存 pi 配置时，网关会自动创建缺失的配置目录。管理台可[检索本机资料](docs/指南/管理台使用.md#智能搜索与索引)、整理提示词与备忘录，或查看[用量手账与森林](docs/功能/用量手账与森林.md)。 |
| 复盘对话 | [自动复盘与群聊](docs/功能/复盘与群聊.md)默认关闭。启用任一功能或手动复盘都可能把已收录的会话发给上游并产生费用。群聊开启时，关闭定时发言仍可能生成工作日记。 |
| 备份或换机 | [配置导出](docs/指南/运维说明.md#配置导出与恢复)默认 ZIP 含 `config.json` 和 `settings/*.json`，可在线导入。配置包和 MCP 导出包可能含凭据。[升级时会清除退役的渠道字段](docs/指南/运维说明.md#升级与回退)。升级、换机或回退前请做[完整备份](docs/指南/运维说明.md#完整迁移)，另存数据库、配对密钥和目录外附件。 |

## 启动设置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `PROXY_ACCESS_KEY` | 空 | 代理 API 密钥，未配置时拒绝代理请求。生产模式拒绝公开示例值。 |
| `PROXY_LOGIN_KEY` | 空 | 管理台和管理接口的独立密码。未设置时由页面引导创建，已有代理密钥仍可用。 |
| `ENABLE_WEB_UI` | `true` | 设为 `false` 关闭管理台和管理接口，保留代理 API 和 `/health`。 |
| `PORT` | `3000` | 监听端口，修改后重启生效。 |
| `ENV` | `production` | 设为 `development` 时仅监听 `127.0.0.1`。 |
| `LOG_LEVEL` | `info` | 运行日志级别，随附 Compose 设为 `warn`。 |
| `LOG_FORMAT` | `text` | 结构化运行日志格式，可选 `text` 或 `json`。访问、鉴权和生命周期事件按 `LOG_LEVEL` 过滤。原有带标签日志保留文本格式。 |
| `LOG_TO_CONSOLE` | `false` | 是否同步输出运行日志到终端。 |
| `GOMEMLIMIT` / `GOGC` | `256MiB` / `50` | Go 运行时软内存上限与 GC 百分比，均可设为 `off`。 |

在「设置 → 请求与日志」调整正文采集、超时、请求体上限与 CORS。超限请求返回 `413`，连接可能关闭。通用上游 SSE 单事件上限为 64 MiB 与请求体上限中的较大值，已开始交付的流不会自动重发。详见[协议兼容边界](docs/功能/渠道与协议.md#协议兼容边界)。

[网关对话](docs/功能/会话与观测.md#网关对话与固定路由)的渠道命中、错误和完成状态会在后台批量保存。异常退出可能丢失尚未写入的最新状态；对话改名和固定渠道仍同步保存。

首次创建配置时，程序默认限量采集请求和响应正文，随附 Compose 关闭两者。旧环境变量仅在新建或迁移无版本配置时补齐缺失字段。[保留期与空间预算](docs/指南/运维说明.md#数据保留与资源预算)

## 核心端点一览

外部调用 `/v1/` 和 `/v1beta/` 时使用 `PROXY_ACCESS_KEY`，例如通过 `x-api-key` 请求头传入。[管理鉴权](docs/开发/架构说明.md#鉴权与停机)使用另一套凭据。请按下表的路径和方法调用，网关不会自动增删末尾的 `/` 或重定向请求。

| 端点 | 用途 |
| --- | --- |
| `POST /v1/messages`、`/v1/messages/count_tokens` | Claude Messages 与本地 Token 估算 |
| `POST /v1/responses`、`/v1/responses/compact` | OpenAI Responses 与历史压缩 |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | 图片生成、编辑与变换 |
| `POST /v1/embeddings`、`/v1/decisions` | 原生向量嵌入与决策 |
| `POST /v1/search`、`/v1/search/read` | [联网搜索与网页正文读取](docs/功能/联网搜索.md)。能力查询只读本地配置。搜索渠道与默认设置共用修订号，保存冲突或结果不明时先[重新加载核对](docs/功能/联网搜索.md#配置渠道)。 |
| `GET /v1/models`、`/v1/models/*model` | 模型目录与详情，支持入口筛选 |
| `GET /v1beta/models`、`/v1beta/models/*model` | Gemini 模型目录与详情 |
| `GET /v1/builtin-skills/:id/config` | [图片生成与联网研究运行配置](docs/功能/客户端与拓展.md#私有连接配置与跨机部署)。新版脚本只读 `connection.json` 和网关配置。旧版图片技能目录下的 `config.json` 请在覆盖安装前备份并手动转填。参考图相对路径以 `--project` 为准，结果从 `images[].path` 读取，联网研究用 `--dir` 指定资料根目录。已安装的旧脚本仍可使用 `GET /v1/official-skills/:id/config`。 |
| `/api/*`、`/admin/*` | 管理接口，通过 `x-api-key` 传 `PROXY_LOGIN_KEY`，初始化端点除外 |
| `GET /health` | 公开健康检查 |

## 开发与文档导航

[文档总目录](docs/README.md)按任务列出指南、功能专题和开发资料。使用 Release 时请阅读对应标签下的文档，默认分支可能包含未发布的改动。

[参与贡献](docs/开发/开发说明.md#参与贡献) · [协作约定](AGENTS.md) · [架构说明](docs/开发/架构说明.md) · [规范与不变量](docs/开发/规范与不变量.md) · [评审清单](docs/开发/代码风格.md#人工与-ai-评审清单) · [提交前检查](docs/开发/开发说明.md#提交前检查)

## 致谢

感谢参与开发、反馈问题和分享经验的贡献者与用户。欢迎到 [LINUX DO](https://linux.do/) 交流。

## 开源协议

[MIT + NO CLAUDE (MITNC-1.0)](LICENSE) © 2025 wangyusong、2026 insistanan
