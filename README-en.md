# api-proxy

<p align="center"><a href="README.md">简体中文</a> | English</p>

api-proxy is a self-hosted LLM API gateway for connecting multiple models, routing upstream channels, and managing clients and request logs. The API and Vue admin UI are bundled into a single Go binary on one port—no Node.js or external database required at runtime.

It suits individuals managing multiple AI coding clients and upstream providers. Proxy API and console access use `PROXY_ACCESS_KEY` and `PROXY_LOGIN_KEY` respectively, with no separate users, roles, or tenant isolation. Initial console password setup for legacy configurations requires the proxy key; complete setup before sharing that key.

[Quick Start](#quick-start) · [API Endpoints](#endpoints) · [Development Docs](#development-and-docs) · [Current Version](VERSION)

## Features

- **Unified access & protocol conversion**: supports Claude, OpenAI (Chat / Responses), Gemini, and Images APIs; see [Protocol compatibility](docs/渠道与协议.md#协议兼容边界) for conversion limits. Embeddings and Decisions retain their native protocols, with selected fields rewritten according to channel settings.
- **Channel routing & resilience**: route by group with failover, circuit breakers, concurrency limits, and session affinity. Sort URLs by latency and name keys. See [Channels and protocols](docs/渠道与协议.md).
- **Content safety & command review**: block or reversibly redact sensitive content, and optionally gate dangerous commands with AI and human review.
- **Observability & usage journal**: store runtime, request, and interception logs in SQLite for the admin UI or `api-proxy logs`; enable the usage journal for a yearly heatmap, daily receipts, and a continuous forest.
- **Quick tests & schedules**: show vision, reasoning, speed, and fingerprint candidate rankings in the model list; test search and page reading on search channels directly; configure automatic fingerprint protocols, top-N count, and interval, alongside group chat, review, extraction, client maintenance, channel lifecycle, cache keepalive, performance scoring, and expired-data cleanup schedules.
- **Client & extension management**: configure Claude Code, Codex (GPT page), OpenCode, pi-agent, DSH, and Antigravity CLI, with version checks and client disguises; manage MCP, Skills, supported native plugins, and local sessions within the [documented support scope](docs/运维说明.md#客户端与拓展).
- **Global AI assistance**: choose the default protocol, channel, and model for internal features, retrying within the same protocol using availability-ranked candidates after a channel failure; Skills, MCP, prompts, and memos can be filtered by AI across content, tags, categories, and groups with a selection rationale.
- **Prompt library and chains**: save, search, tag, and copy prompts; share individual prompts or lists as codes or JSON files, then preview and import with deduplication. Plan branches and merges with draggable nodes and directional links, and save multiple reusable templates.
- **Memos & to-dos**: save freeform text and attachments, organize to-dos by four statuses, search cards, and preview images; cards live in SQLite and attachment files in `Memo/`.
- **Conversation review & group chat**: aggregate local history and gateway logs to generate reviews and prompting profiles; enable “While You're Away” for models to chat using session summaries, with per-member protocol, group, channel, and model selection.

> Note: Content safety, automatic reviews, and group chat are off by default. Scheduled fingerprint checks run every two hours by default and send real upstream requests that may incur charges. Safety checks do not cover every endpoint; see [Content safety](docs/内容安全.md#防护边界与局限). Unsupported cross-protocol features return an explicit error, and model fingerprinting results are for reference only.

## Quick Start

Open `http://localhost:3000` after starting the server. When running the binary without a `.env` file, it creates default configuration with both credentials empty. The UI guides you through setting a proxy API key and a separate browser password, verifying an existing proxy key when present. Saved credentials take effect immediately: clients use `PROXY_ACCESS_KEY` and the browser uses `PROXY_LOGIN_KEY`. The default port is 3000; edit `PORT` in `.env` and restart to change it. See [Console password migration](docs/运维说明.md#控制台密码).

### Docker (recommended)

Set `PROXY_ACCESS_KEY` and a separate `PROXY_LOGIN_KEY` in a `.env` file next to [docker-compose.yml](docker-compose.yml), or in the host environment, then run the following command. Compose refuses to start if either value is missing or empty:

```bash
docker compose up -d
```

Before managing host clients or saving Skills, read [Container files and persistence](docs/运维说明.md#客户端与拓展). See [Build artifacts and releases](docs/开发说明.md#产物与发布) for how container versions relate to source releases.

### Download a Release

Download the binary for your OS and architecture from [Releases](https://github.com/insistanan/api-proxy/releases) (Linux, macOS, and Windows for amd64 and arm64), run it, and complete setup in the UI:

```bash
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

### Build from Source

Requires Go, Node.js, npm, and make (see [Tech stack](docs/技术栈.md); for Windows PowerShell without `make`, see [Development guide](docs/开发说明.md#windows无-make手动构建)). From the repository root:

```bash
npm --prefix frontend ci
make build
```

The binary is written to `dist/api-proxy-go`. Run it and complete initial setup in the UI.

### Make Your First Request

1. Sign in and select your client's entry protocol: Messages for Claude Code, Responses for Codex, or Chat for Chat-compatible clients.
2. Add a channel, select the actual upstream protocol, and enter its URL and upstream key. For example, map the client-facing name `demo-chat` to an upstream model you have confirmed is available, then save. To import it from the catalog, also set the group's model matcher to `demo-chat`; see [Model catalog](docs/渠道与协议.md#模型目录与-token-估算).
3. Run the channel's quick test to check model responses. URL latency testing only checks reachability, not model availability.
4. Point the client at the gateway, set its key to `PROXY_ACCESS_KEY`, and use the configured model name. Typically, Claude Code uses `http://localhost:3000`, while OpenAI-compatible clients use `http://localhost:3000/v1` as their base URL, not a complete request endpoint. For remote deployments, replace the host with the gateway address reachable by the client. Send a message and inspect the channel in Logs. See [Clients and extensions](docs/运维说明.md#客户端与拓展) for where configuration pages modify files.

Without an upstream key, you can try `free` using the [Built-in free pool](docs/渠道与协议.md#内置免费池). Availability depends on the third-party upstream.

## Startup Settings

| Environment variable | Default | Description |
|---|---|---|
| `PROXY_ACCESS_KEY` | Empty | Proxy API only. Set it in the initial UI setup; proxy requests are rejected until configured. Production rejects public example values. |
| `PROXY_LOGIN_KEY` | Empty | Separate password for the browser console and admin endpoints. If unset, the UI guides setup; APIs with an existing proxy key remain available. |
| `ENABLE_WEB_UI` | `true` | Set to `false` to disable the admin UI and endpoints, keeping only the proxy API and `/health`. |
| `PORT` | `3000` | Listening port; edit `.env` and restart to change it. |
| `ENV` | `production` | Set to `development` to bind `127.0.0.1` only. |
| `LOG_LEVEL` | `info` | Runtime log level (the bundled Compose file sets `warn`). |
| `LOG_TO_CONSOLE` | `false` | Also print runtime logs to the terminal. |
| `GOMEMLIMIT` / `GOGC` | `256MiB` / `50` | Go runtime soft memory limit and GC target percentage (also configurable in `.env`, or set to `off`). |

Configuration and databases default to `.config/` in the working directory. Configure body capture, timeouts, request size limits, and CORS in Settings → Requests and Logs (legacy environment variables only backfill missing fields during old-schema migration and never overwrite existing settings).

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude Messages (including streaming) and local token estimation |
| `POST /v1/responses`, `/v1/responses/compact` | OpenAI Responses and history compaction |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | Image generation, editing, and variations |
| `POST /v1/embeddings`, `/v1/decisions` | Embeddings and Decisions (native protocols) |
| `POST /v1/search`, `POST /v1/search/read` | [Web search, capability discovery and page extraction](docs/渠道与协议.md#联网搜索) |
| `GET /v1/models`, `/v1/models/*model` | Model catalog and details, with entry-protocol filtering |
| `GET /v1beta/models`, `/v1beta/models/*model` | Gemini model catalog and details |
| `/api/*`, `/admin/*` | Admin endpoints (pass `PROXY_LOGIN_KEY` via `x-api-key`; login setup endpoints are exempt) |
| `GET /health` | Public health check |

## Development and Docs

Detailed documentation under `docs/` is in Simplified Chinese and describes its source revision. The default branch may include unreleased features. For a release binary, use the corresponding tag's documentation and changelog. See [Contributing](docs/开发说明.md#参与贡献) to participate.

| Document | Covers |
|---|---|
| [Development guide](docs/开发说明.md) | Local development, builds, checks, releases, and forest assets |
| [Operations guide](docs/运维说明.md) | Backups, clients and extensions, upgrades, and troubleshooting |
| [Architecture](docs/架构说明.md) | Module boundaries, request flow, and data ownership |
| [Channels and protocols](docs/渠道与协议.md) | Concurrency, protocol parameters, cache keepalive, and model fingerprints |
| [Content safety](docs/内容安全.md) | Redaction, command review, and coverage limits |
| [Rules and invariants](docs/规范与不变量.md) | Coding rules, test tiers, and performance baselines |
| [Tech stack](docs/技术栈.md) | Toolchain and core dependencies |
| [AGENTS.md](AGENTS.md) | Repository collaboration guidelines |
| [CHANGELOG.md](CHANGELOG.md) | Version history |

Install `generate-image` and `web-research` from Skills → Official skills. Your agent runs them. Other applications can call the Search API directly without installing a skill or enabling Global AI. Export Skills and MCP separately or together; MCP exports include the saved credentials. See [Setup and migration](docs/运维说明.md#官方技能与拓展迁移).

## Acknowledgements

Thanks to all contributors and users who help build the project, report issues, and share feedback.

- Community: [LINUX DO](https://linux.do/)

## License

[MIT](LICENSE) © 2025 wangyusong, 2026 insistanan
