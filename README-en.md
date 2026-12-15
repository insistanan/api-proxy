# api-proxy

<p align="center"><a href="README.md">简体中文</a> | English</p>

api-proxy is a self-hosted LLM API gateway that bundles multi-protocol routing, upstream channel management, client setup, and request observability into a single Go binary. Both the proxy API and Vue admin UI run on one port, with no Node.js or external database required at runtime.

Built for individuals or small trusted setups managing multiple AI coding clients and upstream providers. Proxy API and console access use separate credentials (`PROXY_ACCESS_KEY` and `PROXY_LOGIN_KEY`), with no users, roles, or tenant isolation. Legacy configurations must verify the existing proxy key before setting a console password—complete setup before sharing the proxy key.

[Quick Start](#quick-start) · [API Endpoints](#endpoints) · [Development Docs](#development-and-docs) · [Current Version](VERSION) · [Changelog](CHANGELOG.md)

## Features

**Gateway & Observability**

- **Unified access & protocol conversion**: supports Claude, OpenAI (Chat / Responses), Gemini, and Images APIs (limits in [Protocol compatibility](docs/渠道与协议.md#协议兼容边界)); Embeddings and Decisions stay native with selected channel-level field rewrites. Chat-to-Messages conversion preserves content-filter refusal semantics and explicitly rejects invalid tool identities or indexes.
- **Channel inference modes** follow the request by default. Force GPT Fast or Persistent on or off for Responses upstreams, or Claude Fast for Messages upstreams, regardless of the incoming conversation protocol. See [Channel inference modes](docs/渠道与协议.md#渠道推理模式).
- **Resilient routing**: route by group with failover, dual-layer circuit breakers, branch and shared-upstream concurrency limits, session affinity, URL latency sorting, and named keys; see [Channels and protocols](docs/渠道与协议.md).
- **Content safety & command review**: block or reversibly redact sensitive content locally, with optional AI and human approval for dangerous commands. Credential detection distinguishes token counts from access tokens and still scans the values of count fields. Interception logs group repeated redactions and audit matches by conversation, showing the hit count, latest request and field path. Linked records can show the original value while the local mapping is available.
- **Logs, quick tests & schedules**: store runtime, request, and interception logs in SQLite (query via UI or `api-proxy logs`). Export all retained calls in a conversation as a JSON file with each round’s new input, model reply, and tool calls. Run model and search channel tests and configure schedules and cleanup intervals centrally. The model list shows vision, tool use, and reasoning icons alongside measured tokens per second and the top fingerprint match. Hover over the fingerprint to see the full ranking. Fingerprint reference data refreshes every seven days based on the local cache timestamp; download failures log a warning and retain cached data, with a retry on the next detection after one hour.

**Client & Productivity Workbench**

- **[Messages thinking history](docs/渠道与协议.md#messages-思考与历史)** lets you configure signature requirements per OpenCode V2 model, select thinking parameters for compatible channels, and inspect history, signatures, character counts, and repair retries per upstream attempt.
- **Client & extension management**: configure Claude Code, Codex (GPT page), OpenCode, pi-agent, DSH, and Antigravity CLI (with version checks and client disguises), plus unified MCP, Skills, native plugins, and local session browsing; install `generate-image` and `web-research` from Skills → Official skills and export/restore Skills and MCP (MCP exports include real credentials). See [Clients and extensions](docs/运维说明.md#客户端与拓展) and [Setup and migration](docs/运维说明.md#官方技能与拓展迁移).
- **Image generation** in the official `generate-image` skill defaults to `gpt-image-2`. In Settings → Official Skill Settings, choose a model enabled for `Images` in Model Suggestions, select a model reported by the gateway, or enter a model name.
- **Smart search** provides "Smart search" and "Keyword" modes for Skills, MCP, prompts, and memos. Smart search runs a three-stage funnel: BM25 pre-filtering (up to 10 items), vector matching when an index exists and results are under 10, and AI intent expansion to fill up to 5–10 relevant items (non-mandatory, without invoking the web search protocol); Skills index names and summaries instead of raw full bodies. Download and enable local multilingual, Chinese, or English embedding models in search settings or on the Embeddings page, or choose a remote embeddings channel and a dedicated AI model (or follow global AI). View download progress and storage paths, resume downloads, uninstall models, and remove the shared runtime after uninstalling all local models. [Index and model management](docs/运维说明.md#智能搜索与索引)
- **Prompt library & chains**: tag, search, copy, and share prompts via codes or JSON with deduplicated preview import; drag between ports or click an output and an input to create many-to-many links. Drag a selected node’s edges or corners to resize it. Drafts autosave; save manually to update a chain record. Delete an unsaved copy or a saved record, or revert edits to the last saved version. Two starter templates cover product planning and promotional copy. Edit or delete either one, use it to start an independent record, or save your canvas as a new template.
- **Memos & to-dos**: store freeform text and attachments, track to-dos across four statuses, and preview images (cards live in SQLite; attachment files in `Memo/`).
- **Usage journal, reviews & group chat**: enable the usage journal for a yearly heatmap, daily receipts, and a continuous forest; generate conversation reviews and prompting profiles from local history and gateway logs; enable “While You're Away” for models to chat from session summaries with per-member routing.

> **Heads-up**: Content safety, automatic reviews, and group chat are off by default. Scheduled model fingerprinting runs every two hours by default and sends real upstream requests that may incur charges. Safety checks do not cover every endpoint—see [Coverage limits](docs/内容安全.md#防护边界与局限). Unsupported cross-protocol features return an explicit error, and fingerprint results are for reference only.

## Quick Start

### 1. Choose a Deployment Method

**Docker (recommended)**

Set `PROXY_ACCESS_KEY` and a separate `PROXY_LOGIN_KEY` in a `.env` file next to [docker-compose.yml](docker-compose.yml) or in the host environment (Compose refuses to start if either is missing or empty), then run:

```bash
docker compose up -d
```

Before managing host clients or persisting Skills, see [Container persistence](docs/运维说明.md#客户端与拓展). For how container tags relate to source releases, see [Build artifacts and releases](docs/开发说明.md#产物与发布).

**Download a Release**

Download the binary for your OS and architecture from [Releases](https://github.com/insistanan/api-proxy/releases) (Linux, macOS, and Windows for amd64 and arm64) and run it:

```bash
./api-proxy-linux-amd64
```

```powershell
.\api-proxy-windows-amd64.exe
```

**Build from Source**

Requires Go, Node.js, npm, and `make` (see [Environment & toolchain](docs/开发说明.md#环境与工具链); for Windows PowerShell without `make`, see [Manual build steps](docs/开发说明.md#windows无-make手动构建)). From the repository root:

```bash
npm --prefix frontend ci
make build
```

The binary is written to `dist/api-proxy-go`.

### 2. Complete Initial Setup

Open `http://localhost:3000` once running. Starting a binary with no `.env` generates a default configuration (`PORT` `3000`, both credentials empty), and the UI walks you through creating the proxy API key and a separate browser password (verifying an existing proxy key if present). Changes take effect immediately: clients use `PROXY_ACCESS_KEY` and the browser uses `PROXY_LOGIN_KEY`. To change the port, edit `PORT` in `.env` and restart; see [Console password](docs/运维说明.md#控制台密码).

### 3. Make Your First Request

1. Sign in and select your client's entry protocol (Messages for Claude Code, Responses for Codex, Chat for Chat-compatible clients).
2. Add a channel, pick its actual upstream protocol, and enter the upstream URL and key—for example, map client model `demo-chat` to a confirmed upstream model and save. To expose it in the model catalog, set the group's model matcher to `demo-chat` (see [Model catalog](docs/渠道与协议.md#模型目录与-token-估算)).
3. Run the channel's quick test to verify model replies—URL latency tests only check reachability, not model availability.
4. Point your client at the gateway base URL with `PROXY_ACCESS_KEY` and the configured model name: Claude Code typically uses `http://localhost:3000`, OpenAI-compatible clients use `http://localhost:3000/v1`, **not** a full request path (for remote deployments, use the reachable gateway address). Send a message and check the matched channel in Logs.

Without an upstream key, try model `free` via the [Built-in free pool](docs/渠道与协议.md#内置免费池) (availability depends on the third-party upstream).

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
| `POST /v1/search`, `POST /v1/search/read` | [Web search, capability discovery and page extraction](docs/渠道与协议.md#联网搜索). Both preset and custom channels support quick tests and individual outbound proxy settings. |
| `GET /v1/models`, `/v1/models/*model` | Model catalog and details, with entry-protocol filtering |
| `GET /v1beta/models`, `/v1beta/models/*model` | Gemini model catalog and details |
| `/api/*`, `/admin/*` | Admin endpoints (pass `PROXY_LOGIN_KEY` via `x-api-key`; setup endpoints exempt) |
| `GET /health` | Public health check |

## Development and Docs

Detailed docs under `docs/` are in Simplified Chinese and reflect the current branch source. The default branch may include unreleased changes; for a release binary, follow the matching tag's docs and changelog. See [Contributing](docs/开发说明.md#参与贡献) to participate.

| Document | Covers |
|---|---|
| [Development guide](docs/开发说明.md) | Toolchain, local dev, builds, checks, releases, and forest assets |
| [Operations guide](docs/运维说明.md) | Backups, clients and extensions, upgrades, and troubleshooting |
| [Architecture](docs/架构说明.md) | Module boundaries, request flow, and data ownership |
| [Channels and protocols](docs/渠道与协议.md) | Concurrency, protocol parameters, cache keepalive, fingerprints, and search |
| [Content safety](docs/内容安全.md) | Redaction, command review, and coverage limits |
| [Rules and invariants](docs/规范与不变量.md) | Coding rules, test tiers, and performance baselines |
| [Code style](docs/代码风格.md) | Formatting, naming, language style, and commit message conventions |
| [AGENTS.md](AGENTS.md) | Repository collaboration guidelines |
| [CHANGELOG.md](CHANGELOG.md) | Version history |

## Acknowledgements

Thanks to all contributors and users who help build the project, report issues, and share feedback.

- Community: [LINUX DO](https://linux.do/)

## License

[MIT](LICENSE) © 2025 wangyusong, 2026 insistanan
