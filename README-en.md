# api-proxy

<p align="center"><a href="README.md">简体中文</a> | English</p>

api-proxy is a self-hosted gateway for language models. Point Claude Code, Codex, and other clients at one address. You can then switch providers, configure failover, and see which channel and model handled each request.

A single Go binary serves the API and the admin console on one port. It needs no separate database or Node.js installation. Use it on your own or with people you trust: there are no user accounts, roles, or tenant boundaries.

[Quick start](#quick-start) · [Features](#features) · [Settings](#startup-settings) · [API endpoints](#endpoints) · [Docs](#development-and-docs) · [Version](VERSION) · [Changelog](CHANGELOG.md)

## Quick Start

### 1. Start the gateway

**Run a binary.** Download the file for your platform from [Releases](https://github.com/insistanan/api-proxy/releases). Linux, macOS, and Windows builds are available for amd64 and arm64. Start the gateway from the same directory each time: it stores settings and databases in `.config/` under the working directory by default.

```bash
chmod +x ./api-proxy-linux-amd64
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

**Docker Compose.** Set `PROXY_ACCESS_KEY` and a separate `PROXY_LOGIN_KEY` in the host environment or in a `.env` file next to [docker-compose.yml](docker-compose.yml). Compose requires both values.

```bash
docker compose up -d
```

The default mounts exclude Skills, memo attachments, and client directories. See [container storage](docs/指南/运维说明.md#客户端与拓展) before using those features. The `latest` image has a [separate release cycle](docs/开发/开发说明.md#产物与发布).

**Build from source.** Install [Go, Node.js, npm, and make](docs/开发/开发说明.md#环境与工具链), then run the following from the repository root. On Windows without `make`, use the [PowerShell instructions](docs/开发/开发说明.md#windows无-make手动构建).

```bash
npm --prefix frontend ci
make build
./dist/api-proxy-go
```

### 2. Sign in

Open `http://localhost:3000`. If you run the binary without a `.env` file, the gateway creates one and prompts you for both credentials. If you already have a proxy key, verify it before setting the console password. Finish setup before sharing the proxy key. See [password resets and port changes](docs/指南/运维说明.md#控制台密码).

| Credential | Where to enter it |
|---|---|
| `PROXY_LOGIN_KEY` | Browser sign-in page |
| `PROXY_ACCESS_KEY` | Client connecting to the gateway |
| Provider API key | Channel settings in the console |

### 3. Send a message

Select the entry protocol your client speaks. These examples assume a local gateway. For a remote gateway, replace `localhost` with a reachable host. Enter the base URL without the full request path.

| Client | Entry protocol | Typical base URL |
|---|---|---|
| Claude Code | Messages | `http://localhost:3000` |
| Codex | Responses | `http://localhost:3000/v1` |
| OpenAI Chat-compatible client | Chat | `http://localhost:3000/v1` |

1. Add a channel under that entry protocol. Select the [upstream protocol](docs/功能/渠道与协议.md#协议兼容边界) your provider supports and enter its URL and key.
2. Map a client model name such as `demo-chat` to an available upstream model and save. To list it in the [model catalog](docs/功能/渠道与协议.md#模型目录与-token-估算), also set the group's model matcher to `demo-chat`.
3. Enter the base URL, proxy key, and model name in your client. Send a message and check Logs → Model calls for the channel and mapping target. The list flags differences between the model sent and the [model reported by the upstream](docs/功能/会话与观测.md#上游响应模型).

No provider key yet? Try `free` with the [built-in free pool](docs/功能/渠道与协议.md#内置免费池). Kilo catalog downloads and model calls use the host’s manual system proxy when enabled and connect directly when it’s off. The gateway’s global proxy setting has no effect on Kilo. By default, `free` selects models by health. Drag models in the free pool to set a shared priority order for all four conversation protocols. Refreshing the catalog preserves the order of retained models. The gateway retries an interrupted download once and keeps the previous list if the fetch fails. A third party receives the request and determines availability.

> **Costs:** A URL latency check only tests connectivity. Quick tests call the model. [Model fingerprinting](docs/功能/渠道与协议.md#模型指纹) runs every two hours by default and may incur charges. Turn it off in Settings → Scheduled tasks.

## Features

- **Routing and conversion.** Group channels, promote channels temporarily, limit concurrency, configure circuit breakers and failover, and deterministically compress historical images. The upstream protocol determines which [inference modes](docs/功能/渠道与协议.md#渠道推理模式) are available. For OpenCode V2 signatures, see [Messages thinking history](docs/功能/渠道与协议.md#messages-思考与历史).
- **Upstream rate limits** use separate cooldowns for each endpoint, protocol, and key. For each ordinary 429 rate limit, the gateway waits one tenth of the upstream `Retry-After`. Click **Skip this cooldown** (跳过本次) on the Channels page to end it early. A missing or invalid header triggers exponential backoff. Model capacity errors keep the full upstream wait. A final 429 includes the remaining wait in seconds in `Retry-After`. A full local queue or a queue timeout returns 503.
- **[Client identity](docs/功能/渠道与协议.md#身份伪装的处理范围)** can be set per channel. Across all four conversation endpoints, Antigravity updates the opening identity declaration and keeps the OpenCode tool and project instructions that follow it. For requests referencing an explicit Gemini cache, the identity setting only affects headers.
- **Request history and safety.** Pin per-conversation channels, export retained turns from the conversation trace, or query logs offline with the [logs CLI](docs/功能/会话与观测.md#命令行查询工具api-proxy-logs). Content safety is off by default. Enable blocking, reversible local redaction, or command review after checking [which endpoints and fields are covered](docs/功能/内容安全.md#防护边界与局限). The IP rule checks public addresses by default. You can extend it to all addresses.
- **Review safety decisions.** [Audit records](docs/功能/内容安全.md#拦截记录与原文查看) show the action taken and let admins reveal values while their references are valid. In redaction mode, newly detected credentials in response tool arguments are logged and delivered unchanged. Deleting records retains allowlist rules and associated encrypted values.
- **Manage exceptions.** [Exact values and wildcard patterns](docs/功能/内容安全.md#放行列表) are managed separately. Migrated entries treat `*` literally. Back up `blocked-logs.db` before an [upgrade or rollback](docs/指南/运维说明.md#升级与回退). Configuration exports exclude allowlist entries.
- **Client settings.** Configure Claude Code, Codex, OpenCode, pi-agent, DSH, and Antigravity CLI, browse local client histories, manage MCP servers and native plugins, install, upgrade, or overwrite remote or built-in `generate-image` and `web-research` skills, or [migrate Skills and MCP](docs/功能/客户端与拓展.md#内置技能与拓展迁移). Settings also supports live `.zip` configuration export and import (including `.config/settings/` domain files) without restarting the gateway. Configuration exports and exports that include MCP contain real credentials.
- **Console tools.** [Search your own material](docs/指南/管理台使用.md#智能搜索与索引), organize prompts and memos, or track usage with the [journal, forest, and timers](docs/功能/用量手账与森林.md). [Automatic reviews and group chat](docs/功能/复盘与群聊.md) are off by default and may incur charges when enabled. If the connection drops, [check what was saved](docs/指南/管理台使用.md#如何核对写入结果) before trying again.

## Startup Settings

| Environment variable | Default | Description |
|---|---|---|
| `PROXY_ACCESS_KEY` | Empty | Proxy API key; set via initial UI setup (requests rejected until set). Production rejects public example values. |
| `PROXY_LOGIN_KEY` | Empty | Separate password for the browser console and admin endpoints; guided setup when unset, while an existing proxy key keeps working. |
| `ENABLE_WEB_UI` | `true` | Set to `false` to disable the admin UI and endpoints, keeping only the proxy API and `/health`. |
| `PORT` | `3000` | Listening port; edit `.env` and restart to change it. |
| `ENV` | `production` | Set to `development` to bind `127.0.0.1` only. |
| `LOG_LEVEL` | `info` | Runtime log level (the bundled Compose file sets `warn`). |
| `LOG_TO_CONSOLE` | `false` | Also print runtime logs to the terminal. |
| `GOMEMLIMIT` / `GOGC` | `256MiB` / `50` | Go runtime soft memory limit and GC target percentage (configurable in `.env`, or set to `off`). |

Configuration and databases default to `.config/` in the working directory. Adjust body capture, timeouts, request size limits, and CORS in Settings → Requests and Logs (legacy environment variables only backfill missing fields during old-schema migration and never overwrite saved settings).

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude Messages (including streaming) and local token estimation |
| `POST /v1/responses`, `/v1/responses/compact` | OpenAI Responses and history compaction |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | Image generation, editing, and variations |
| `POST /v1/embeddings`, `/v1/decisions` | Embeddings and Decisions (native protocols) |
| `POST /v1/search`, `POST /v1/search/read` | [Web search, capability discovery and page extraction](docs/功能/联网搜索.md). Capability discovery reads local settings. Both preset and custom channels support quick tests and individual outbound proxy settings. |
| `GET /v1/models`, `/v1/models/*model` | Model catalog and details, with entry-protocol filtering |
| `GET /v1beta/models`, `/v1beta/models/*model` | Gemini model catalog and details |
| `/api/*`, `/admin/*` | Admin endpoints (pass `PROXY_LOGIN_KEY` via `x-api-key`; setup endpoints exempt) |
| `GET /health` | Public health check |

## Development and Docs

The guides in `docs/` are in Simplified Chinese and describe the current branch. The default branch may include unreleased changes. For a release binary, use the docs and changelog from the matching tag.

Start with [Contributing](docs/开发/开发说明.md#参与贡献). For changes to console settings or channel protocols, [trace the change across the backend and frontend](docs/开发/开发说明.md#跨端改动). Before committing, follow the [review checklist](docs/开发/代码风格.md#人工与-ai-评审清单) and [pre-commit checks](docs/开发/开发说明.md#提交前检查).

| I want to… | Guide (in Chinese) |
|---|---|
| Browse the full documentation index | [Docs index](docs/README.md) |
| Use Global AI, prompts, memos, or search | [Console guide](docs/指南/管理台使用.md) |
| Move a deployment, check storage budgets, or roll back | [Operations](docs/指南/运维说明.md) |
| Configure failover, promotions, free pool, or conversions | [Channels and protocols](docs/功能/渠道与协议.md) |
| Pin conversation routes, inspect logs, or run the logs CLI | [Sessions and observability](docs/功能/会话与观测.md) |
| Configure clients, MCP, native plugins, Skills, or built-in skills | [Clients and extensions](docs/功能/客户端与拓展.md) |
| Review redaction, allowlists, and command approval | [Content safety](docs/功能/内容安全.md) |
| Use web search, usage forest, or reviews and group chat | [Web search](docs/功能/联网搜索.md) · [Usage journal and forest](docs/功能/用量手账与森林.md) · [Reviews and group chat](docs/功能/复盘与群聊.md) |
| Find the code that owns a request or a database | [Architecture](docs/开发/架构说明.md) |
| Run locally or prepare a release | [Development](docs/开发/开发说明.md) |
| Contribute changes | [Repository instructions](AGENTS.md) · [Invariants and tests](docs/开发/规范与不变量.md) · [Code style](docs/开发/代码风格.md) |

## Acknowledgements

Thanks to all contributors and users who help build the project, report issues, and share feedback.

- Community: [LINUX DO](https://linux.do/)

## License

[MIT](LICENSE) © 2025 wangyusong, 2026 insistanan
