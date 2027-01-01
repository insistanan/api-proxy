# api-proxy

<p align="center"><a href="README.md">简体中文</a> | English</p>

api-proxy is a self-hosted model gateway. Point Claude Code, Codex, and other clients at one address. From the console you can switch providers, set up failover, and see which channel and model handled a request.

One Go binary serves the API and console on the same port. You don't need a separate database or Node.js installation to run it. The gateway has no user accounts, roles, or tenant isolation. Use it on your own or with people you trust.

[Quick start](#quick-start) · [Features](#features) · [Settings](#startup-settings) · [API endpoints](#endpoints) · [Docs index](docs/README.md) · [Version](VERSION) · [Changelog](CHANGELOG.md)

## Quick Start

### 1. Start the gateway

> **Check access before starting.** Production mode listens on all network interfaces by default. Restrict access to the port and finish setup before sharing the proxy key. The gateway stores eligible [local client conversations](docs/功能/复盘与群聊.md#对话复盘与用户画像) it can read in `insights.db`, even with request body capture, automatic reviews, and group chat all off. To prevent collection, restrict the service account's read access or leave client history directories unmounted.

Choose one of the following methods. Start the gateway from the same directory each time. Settings and databases default to `.config/` under the working directory.

**Run a binary**

Download the file for your platform from [Releases](https://github.com/insistanan/api-proxy/releases). Linux, macOS, and Windows builds are available for amd64 and arm64. The examples below use amd64 on Linux and Windows (PowerShell).

```bash
chmod +x ./api-proxy-linux-amd64
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

**Docker Compose**

Set `PROXY_ACCESS_KEY` and a separate `PROXY_LOGIN_KEY` in the host environment or in a `.env` file next to [docker-compose.yml](docker-compose.yml). Compose requires both values.

```bash
docker compose up -d
```

The default mounts exclude Skills, memo attachments, and client directories. See [container storage](docs/指南/运维说明.md#客户端与拓展) before using those features. The `latest` image has a [separate release cycle](docs/开发/开发说明.md#产物与发布).

**Build from source**

Install [Go, Node.js, npm, and make](docs/开发/开发说明.md#环境与工具链), then run the following from the repository root. On Windows without `make`, use the [PowerShell instructions](docs/开发/开发说明.md#windows无-make手动构建).

```bash
npm --prefix frontend ci
make build
./dist/api-proxy-go
```

### 2. Sign in

Open `http://localhost:3000` on the gateway host. If the binary can't find a `.env` file, it creates one. Follow the prompts to set any missing credentials. If one credential is already set, verify it before creating the other. Use different values for the proxy key and the console password. See [password resets and port changes](docs/指南/运维说明.md#控制台密码).

| Credential | Where to enter it |
| --- | --- |
| `PROXY_LOGIN_KEY` | Console sign-in page |
| `PROXY_ACCESS_KEY` | Client connecting to the gateway |
| Provider API key | Channel settings in the console |

### 3. Send a message

Choose the entry protocol your client uses. These examples assume a local gateway. For a remote gateway, replace `localhost` with a reachable host. Leave the full request path out of the base URL.

| Client | Entry protocol | Typical base URL |
| --- | --- | --- |
| Claude Code | Messages | `http://localhost:3000` |
| Codex | Responses | `http://localhost:3000/v1` |
| OpenAI Chat-compatible client | Chat | `http://localhost:3000/v1` |

Saving a model on the GPT settings page automatically enables the [Codex model catalog](docs/功能/客户端与拓展.md#codex-模型目录). If an earlier version saved the catalog without enabling it, click **启用目录** (Enable catalog) and restart Codex. You don't need to change the default model.

If you don't have a provider key, enter the base URL and proxy key in your client and try the model name `free` with the [built-in free pool](docs/功能/渠道与协议.md#内置免费池). A third party receives the request. Kilo catalog downloads and model calls follow the host's manual system proxy settings independently of the gateway's global proxy.

To use your own provider, try setting up the example alias `demo-chat`.

1. Add a channel under the client's entry protocol. Choose the [upstream protocol](docs/功能/渠道与协议.md#协议兼容边界) your provider supports and enter its URL and key.
2. Put the channel in a custom group with `demo-chat` as its matcher. The matcher appears in the [model catalog](docs/功能/渠道与协议.md#模型目录与-token-估算).
3. Leave the channel's default model blank and map `demo-chat` to the provider's model name. The gateway [selects a group and channel](docs/功能/渠道与协议.md#渠道池状态选渠优先级与临时促销) first. It then uses the channel default, a matching rule, or the original client model name, in that order. This also applies to fallback channels.
4. Enter the base URL, proxy key, and `demo-chat` in your client. Send a message. In Monitoring → Logs → Model calls, check the channel, mapping target, and [model reported by the upstream](docs/功能/会话与观测.md#上游响应模型).

> **Costs**
>
> URL latency checks only test connectivity. Quick tests call the model. [Model fingerprinting](docs/功能/渠道与协议.md#模型指纹) samples models every two hours by default and may incur charges. You can turn it off in Settings → Scheduled tasks. For API updates, read and submit the [complete schedule form](docs/功能/渠道与协议.md#定时任务).

## Features

| Task | Where to start |
| --- | --- |
| Configure routing | [Channels and protocols](docs/功能/渠道与协议.md) covers mappings, promotions, inference modes, image handling, and free model ordering. On load, the gateway converts legacy `compatibility` settings to an [explicit client identity](docs/功能/渠道与协议.md#身份伪装的处理范围) based on the entry protocol. Pass `channelType` to `POST /api/upstream/models` and both `protocol` and `identity` to `PUT /api/settings/client-disguise`. The Channels page reads switches and identities from the gateway. Refresh before changing a setting shown as unknown. Uncertain group-order saves trigger a read; a failed read never resubmits the save. Enable automatic version updates under Client disguise. [Scheduled tasks](docs/功能/渠道与协议.md#定时任务) only controls the sync interval. For rate limits, see [concurrency, cooldowns, and failover](docs/功能/渠道与协议.md#并发控制与故障转移). |
| Trace requests | [Pin the source channel for a conversation](docs/功能/会话与观测.md#网关对话与固定路由), [filter upstream attempts by error type](docs/功能/会话与观测.md#判断一次尝试为什么失败) to distinguish interrupted streams, timeouts, and rejections, export traces, or [query logs offline](docs/功能/会话与观测.md#命令行查询工具api-proxy-logs). |
| Read local sessions | In Observability → Conversations, search across five clients, filter by project, jump to user messages in the [conversation outline](docs/功能/客户端与拓展.md#本机会话阅读器), or search within a session. Preview deletion targets before confirming. Deletion is permanent. |
| Protect sensitive data | [Content safety](docs/功能/内容安全.md) is off by default. Check coverage, reversible redaction, allowlists, and command review before enabling it. In redaction mode, the gateway records detections of new credentials in response tool arguments and delivers those values unchanged. |
| Orchestrate local agents | Connect workspaces, agents, and tasks on the [canvas](docs/功能/智能体编排.md) or register the current OpenCode input while the gateway is online. Native handoffs support natural-language instructions (as well as explicit JSON plans) to select models and reasoning levels across clients, reuse sessions, and share deliverables with direct dependents. Managed execution supports OpenCode 2.x, Codex (`codex app-server`), Claude Code (`stream-json`), and Pi (`pi --mode rpc`) on the gateway host under the same OS account, with built-in Skill 4.8.0 enabled for participating clients. Managed Claude Code uses SDK MCP for registration and reporting without temporary files or shell grants; other clients require Python 3.10+. Enable automatic OpenCode handoffs on the orchestration page to specify a model and reasoning level for one new session without manually selecting the skill. A full model ID without a client name targets OpenCode. A single handoff sends a brief, with direct deliverables on demand and optional review in the original session. Recovery, image sharing and text history are separate options. History is off by default; enabling it can send text from the upstream OpenCode session up to the handoff boundary to the target model. Omit the model for a new session to use the target client's native default. The gateway checks the effective configuration before dispatch and stops if the requested level is unsupported. Models are starting configurations: manual model switches and conversation are allowed. Append tasks with prerequisites from the conversation or run monitor. Open a task to read its local session, queue a follow-up with attachments or answer a decision in the same task. Local session lists and readers refresh every 10 seconds. Codex can initiate a text handoff with `$agent-orchestration` when the active turn is verifiable. DSH ACP and Pi Roam (default instance with the `apx.flow` plugin) can receive text tasks and return results directly. Tasks can modify files and incur charges. Automatic continuation is off by default and never switches models or lowers reasoning effort. [Back up and archive v2 runtime data](docs/指南/运维说明.md#智能体编排运行库归档) before upgrading. |
| Manage clients and personal material | [Clients and extensions](docs/功能/客户端与拓展.md) covers six clients, MCP servers, plugins, and Skills. Claude Code supports skipping first-run onboarding, selecting the default model and effort, and managing [context and privacy](docs/功能/客户端与拓展.md#claude-code-窗口与隐私). For unset options, the console defaults to 85% auto-compaction and disables telemetry, error reporting, feedback, and prompt suggestions on save. The lean proxy preset also sets a 200K context and disables nonessential traffic (including auto-updates). The gateway creates the pi configuration directory on first save if it is missing. The Pi page includes Pi and Pi Roam tabs; Pi Roam manages providers per instance and shares prompts, MCP, and Skills under `~/.config/pi`. Use the console to [search local material](docs/指南/管理台使用.md#智能搜索与索引), organize prompts and memos, or track usage in the [journal and forest](docs/功能/用量手账与森林.md). |
| Review conversations | [Automatic reviews and group chat](docs/功能/复盘与群聊.md) are off by default. Enabling either feature or starting a manual review can send stored conversations to providers and incur charges. Group chat can generate work diaries even with scheduled messages off. |
| Back up or migrate | [Configuration exports](docs/指南/运维说明.md#配置导出与恢复) default to a ZIP containing `config.json` and `settings/*.json`. Import it without restarting. Configuration and MCP exports may contain credentials. [Upgrades remove retired channel fields](docs/指南/运维说明.md#升级与回退). Before upgrading, migrating or rolling back, [back up the full installation](docs/指南/运维说明.md#完整迁移), including databases, paired keys, and external attachments. |

[Channel settings](docs/功能/渠道与协议.md#并发控制与故障转移) let individual channels skip HTTP 429 cooldowns. For regular model requests, the gateway tries other eligible candidates first, then retries temporarily rate-limited candidates at short intervals without a retry count limit. The channel still records 429 failures but excludes them from circuit breaking. [Client settings](docs/功能/客户端与拓展.md) offer model deletion from the list (custom models only for GPT) and separate DSH and shared Skills targets.

## Startup Settings

| Environment variable | Default | Description |
| --- | --- | --- |
| `PROXY_ACCESS_KEY` | Empty | Proxy API key. Requests are rejected until set. Production rejects public example values. |
| `PROXY_LOGIN_KEY` | Empty | Separate password for the browser console and admin endpoints. Setup prompts for a missing password while an existing proxy key keeps working. |
| `ENABLE_WEB_UI` | `true` | Set to `false` to disable the console and admin endpoints while keeping the proxy API and `/health`. |
| `PORT` | `3000` | Listening port. Restart after changing it. |
| `ENV` | `production` | Set to `development` to bind to `127.0.0.1` only. |
| `LOG_LEVEL` | `info` | Runtime log level. The bundled Compose file sets `warn`. |
| `LOG_FORMAT` | `text` | Structured runtime logs support `text` and `json`. `LOG_LEVEL` filters access, authentication and lifecycle events. Existing tagged log lines keep their text format. |
| `LOG_TO_CONSOLE` | `false` | Also print runtime logs to the terminal. |
| `GOMEMLIMIT` / `GOGC` | `256MiB` / `50` | Go runtime soft memory limit and GC target percentage. Both accept `off`. |

Adjust body capture, timeouts, request size limits, and CORS in Settings → Requests and Logs. Oversized requests return `413` and may close the connection. The standard upstream SSE reader limits each event to the larger of 64 MiB and the request body limit. The gateway does not replay a stream once delivery has started. It can rebuild missing or `null` Responses `output` from complete items and removes unused top-level `null` placeholders from Messages events. See [protocol limits](docs/功能/渠道与协议.md#协议兼容边界).

The default wait for response headers after upload is 120 seconds, including for quick tests and capability probes. Conversations that explicitly request high reasoning effort get 600 seconds by default, even when a Responses request lists the image generation tool. The overall timeout still caps non-streaming requests. If the extended wait times out, the gateway does not resend the request. See [reasoning timeouts](docs/指南/运维说明.md#高强度推理超时).

The gateway saves channel selections, errors, and completion status for [gateway conversations](docs/功能/会话与观测.md#网关对话与固定路由) in background batches. An unexpected shutdown may lose the latest unsaved updates. Renaming a conversation and pinning a channel still save synchronously.

New configurations capture bounded request and response bodies by default. The bundled Compose file disables both on first setup. Legacy environment variables only fill missing fields in new or unversioned configurations. See [retention and storage budgets](docs/指南/运维说明.md#数据保留与资源预算).

## Endpoints

For external requests to `/v1/` and `/v1beta/`, send `PROXY_ACCESS_KEY` in a supported header such as `x-api-key`. [Admin requests](docs/开发/架构说明.md#鉴权与停机) use separate credentials. Use the paths and methods shown below. The gateway does not redirect requests to add or remove a trailing slash.

| Endpoint | Purpose |
| --- | --- |
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude Messages and local token estimation |
| `POST /v1/responses`, `/v1/responses/compact` | OpenAI Responses and history compaction |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | Image generation, editing, and variations |
| `POST /v1/embeddings`, `/v1/decisions` | Native Embeddings and Decisions APIs |
| `POST /v1/search`, `/v1/search/read` | [Web search and page extraction](docs/功能/联网搜索.md). Capability discovery only reads local settings. Search channels and defaults share a revision. [Reload and verify](docs/功能/联网搜索.md#配置渠道) after a conflict or an uncertain save. |
| `GET /v1/models`, `/v1/models/*model` | Model catalog and details with entry-protocol filtering |
| `GET /v1beta/models`, `/v1beta/models/*model` | Gemini model catalog and details |
| `GET /v1/builtin-skills/:id/config` | [Image generation and web research settings](docs/功能/客户端与拓展.md#私有连接配置与跨机部署). New scripts read only `connection.json` and gateway settings. Back up any old `generate-image/config.json` and transfer its settings manually before reinstalling. Reference paths are relative to `--project`. Read image paths from `images[].path` and use `--dir` for the research output root. Older installations can still use `GET /v1/official-skills/:id/config`. |
| `/api/*`, `/admin/*` | Admin endpoints. Pass `PROXY_LOGIN_KEY` via `x-api-key` except during initialization. |
| `GET /health` | Public health check |

## Development and Docs

The [documentation index](docs/README.md) groups the Chinese guides by task. For release binaries, read the docs at the matching tag. The default branch may include unreleased changes.

[Contributing](docs/开发/开发说明.md#参与贡献) · [Repository instructions](AGENTS.md) · [Architecture](docs/开发/架构说明.md) · [Invariants and tests](docs/开发/规范与不变量.md) · [Review checklist](docs/开发/代码风格.md#人工与-ai-评审清单) · [Pre-commit checks](docs/开发/开发说明.md#提交前检查)

## Acknowledgements

Thanks to everyone who contributes, reports issues, or shares feedback. Join the community at [LINUX DO](https://linux.do/).

## License

[MIT + NO CLAUDE (MITNC-1.0)](LICENSE) © 2025 wangyusong, 2026 insistanan
