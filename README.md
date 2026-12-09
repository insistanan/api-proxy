# api-proxy

<p align="center">简体中文 | <a href="README-en.md">English</a></p>

api-proxy 是一个自托管 LLM API 网关，用来统一接入多模型、调度上游渠道并管理客户端与调用记录。API 与 Vue 管理台打包在同一个 Go 二进制中，单端口运行，无需 Node.js 或独立数据库。

适合个人管理多种 AI 编程客户端与上游渠道。代理 API 与控制台分别使用 `PROXY_ACCESS_KEY` 和 `PROXY_LOGIN_KEY`，没有独立用户、角色或租户隔离。旧配置首次设置控制台密码时需要验证代理密钥；请先完成初始化再分享代理密钥。

[快速开始](#快速开始) · [API 端点](#核心端点一览) · [开发文档](#开发与文档导航) · [当前版本](VERSION)

## 主要功能

- **统一接入与协议转换**：支持 Claude、OpenAI（Chat / Responses）、Gemini 与图片接口，转换范围见[协议兼容边界](docs/渠道与协议.md#协议兼容边界)；Embeddings 和 Decisions 保持原生协议，按渠道配置改写指定字段。
- **渠道调度与高可用**：按分组调度上游渠道，支持故障转移、熔断、并发限制与会话绑定；支持 URL 测速排序和 Key 命名，详见[渠道与协议](docs/渠道与协议.md)。
- **内容安全与命令审核**：支持敏感内容阻断或可逆脱敏，并可对危险命令启用 AI + 人工审核。
- **可观测与用量手账**：SQLite 记录运行、调用与拦截日志，支持管理台与 `api-proxy logs` 查询；开启用量手账后可查看年度热力图、每日票据与连续森林。
- **客户端与拓展管理**：一站式配置 Claude Code、Codex（GPT 页）、OpenCode、pi-agent、DSH 与 Antigravity CLI（含版本检查与客户端伪装），统一管理 MCP、Skills、受支持的原生插件并阅读本机会话；支持范围见[客户端与拓展](docs/运维说明.md#客户端与拓展)。
- **常用提示词库**：按标签保存、搜索与复制提示词，通过分享码或 JSON 文件分享单条或列表，并预览、去重导入。
- **对话复盘与群聊**：汇总本机历史与网关日志生成复盘与提问画像；开启「主人不在家」后，模型可基于会话摘要参与群聊，成员可手动指定协议、分组、渠道和模型。

> 说明：内容安全、自动复盘与群聊默认关闭（自动复盘与群聊开启后会发起模型调用）；安全检查不覆盖所有入口，见[内容安全](docs/内容安全.md#防护边界与局限)。跨协议不支持的能力会直接报错；模型指纹结果仅供参考。

## 快速开始

启动后访问 `http://localhost:3000`。直接运行二进制且没有 `.env` 时，会自动创建默认配置，两项密钥留空，由 UI 引导填写代理 API 密钥和独立的浏览器密码；已有代理密钥时先验证原密钥。保存后立即生效，客户端使用 `PROXY_ACCESS_KEY`，浏览器使用 `PROXY_LOGIN_KEY`。默认端口为 3000，可手动修改 `.env` 中的 `PORT` 后重启。迁移与写回规则见[控制台密码](docs/运维说明.md#控制台密码)。

### Docker 部署（推荐）

先在 [docker-compose.yml](docker-compose.yml) 同目录的 `.env` 或宿主环境中设置 `PROXY_ACCESS_KEY` 和独立的 `PROXY_LOGIN_KEY`，再执行以下命令；任一值缺失或为空时 Compose 会拒绝启动：

```bash
docker compose up -d
```

管理宿主机客户端或保存 Skills 前，先阅读[容器文件与持久化说明](docs/运维说明.md#客户端与拓展)。镜像版本与源码发布的关系见[产物与发布](docs/开发说明.md#产物与发布)。

### 下载预编译文件

在 [Releases](https://github.com/insistanan/api-proxy/releases) 下载对应平台文件（支持 Linux / macOS / Windows 的 amd64 与 arm64），直接运行后在 UI 完成首次配置：

```bash
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

### 从源码构建

需要 Go、Node.js、npm 和 `make`（版本见[技术栈](docs/技术栈.md)，Windows 无 make 的构建方式见[开发说明](docs/开发说明.md#本地开发与构建)）。在仓库根目录执行：

```bash
npm --prefix frontend ci
make build
```

产物输出到 `dist/api-proxy-go`，直接运行并在 UI 完成首次配置即可。

### 完成第一次调用

1. 登录管理台，选择客户端使用的入口：Claude Code 用 Messages，Codex 用 Responses，Chat 兼容客户端用 Chat。
2. 新建渠道，选择上游实际协议，填写上游地址与上游 Key；例如把客户端模型名 `demo-chat` 映射到你已确认可用的上游模型并保存。需要从模型目录导入客户端时，再把对应分组的模型匹配词设为 `demo-chat`，见[模型目录](docs/渠道与协议.md#模型目录与-token-估算)。
3. 用渠道「快捷测试」确认模型能响应；测速只证明地址可达，不能代替模型调用测试。
4. 将客户端 API 地址指向网关、Key 设置为 `PROXY_ACCESS_KEY`，模型填上一步配置的名称。通常 Claude Code 的地址为 `http://localhost:3000`，OpenAI 兼容客户端的 base URL 为 `http://localhost:3000/v1`，不要填写完整的请求端点；远程部署将主机替换为客户端可访问的网关地址。发起对话后在「日志」核对渠道。配置页的文件操作位置见[客户端与拓展](docs/运维说明.md#客户端与拓展)。

暂时没有上游 Key 时，可按[内置免费池](docs/渠道与协议.md#内置免费池)使用 `free` 测试；可用性取决于第三方上游。

## 启动设置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `PROXY_ACCESS_KEY` | 空 | 仅用于代理 API；可在 UI 首次填写，未设置时拒绝代理请求。生产模式拒绝公开示例值。 |
| `PROXY_LOGIN_KEY` | 空 | 浏览器控制台与管理接口的独立密码；未设置时 UI 引导创建，已配置代理密钥的 API 可继续使用。 |
| `ENABLE_WEB_UI` | `true` | 设为 `false` 时关闭管理台与管理接口，仅保留代理 API 和 `/health`。 |
| `PORT` | `3000` | 监听端口；手动修改 `.env` 后重启生效。 |
| `ENV` | `production` | 设为 `development` 时仅监听 `127.0.0.1`。 |
| `LOG_LEVEL` | `info` | 运行日志级别（随附 Compose 文件设为 `warn`）。 |
| `LOG_TO_CONSOLE` | `false` | 是否同时输出运行日志到终端。 |

配置与数据库默认存放在工作目录的 `.config/`。正文采集、超时、请求体上限和 CORS 等运行策略在管理台「设置 → 请求与日志」中配置（旧环境变量仅用于旧版配置缺字段迁移，不会覆盖已有设置）。

## 核心端点一览

| 端点 | 用途 |
|---|---|
| `POST /v1/messages`、`/v1/messages/count_tokens` | Claude Messages（含流式）与本地 Token 估算 |
| `POST /v1/responses`、`/v1/responses/compact` | OpenAI Responses 与历史压缩 |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | 图片生成、编辑与变换 |
| `POST /v1/embeddings`、`/v1/decisions` | 向量嵌入与决策（保持原生协议） |
| `GET /v1/models`、`/v1/models/*model` | 模型目录与详情，支持入口筛选 |
| `GET /v1beta/models`、`/v1beta/models/*model` | Gemini 模型目录与详情 |
| `/api/*`、`/admin/*` | 管理接口（通过 `x-api-key` 传 `PROXY_LOGIN_KEY`；登录初始化端点除外） |
| `GET /health` | 公开健康检查 |

## 开发与文档导航

`docs/` 下的详细文档为简体中文，描述所在源码版本；默认分支可能包含未发布功能。使用 Release 二进制时，请优先查看对应 tag 的文档与变更记录。贡献方式见[开发说明](docs/开发说明.md#参与贡献)。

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

`.claude/skills/generate-image` 是仓库配套的生图技能（提示词编写、单图拆解与画风蒸馏），按需在本地启用。

## 致谢

感谢所有参与开发、反馈问题与分享经验的贡献者和用户。

- 社区交流：[LINUX DO](https://linux.do/)

## 开源协议

[MIT](LICENSE) © 2025 wangyusong、2026 insistanan
