# api-proxy

<p align="center"><a href="README.md">简体中文</a> | English</p>

api-proxy is a self-hosted LLM API gateway for connecting multiple models, routing upstream channels, and managing clients and request logs. The API and Vue admin UI are bundled into a single Go binary on one port—no Node.js or external database required at runtime.

[Quick Start](#quick-start) · [API Endpoints](#endpoints) · [Development Docs](#development-and-docs) · [Current Version](VERSION)

## Features

- **Unified access & protocol conversion**: supports Claude, OpenAI (Chat / Responses), Gemini, and Images APIs with capability-aware conversion; Embeddings and Decisions pass through unchanged.
- **Channel routing & resilience**: route by group with failover, circuit breakers, concurrency limits, and session affinity.
- **Content safety & command review**: block or reversibly redact sensitive content, and optionally gate dangerous commands with AI and human review.
- **Observability & usage journal**: store runtime, request, and interception logs in SQLite for the admin UI or `api-proxy logs`; enable the usage journal for a yearly heatmap, daily receipts, and a continuous forest.
- **Client & extension management**: configure Claude Code, Codex (GPT page), OpenCode, pi-agent, and DSH (including client version overrides), manage MCP, Skills, and supported native plugins, and browse local sessions.
- **Prompt library**: save, search, tag, and copy reusable prompts; share individual prompts or lists as codes or JSON files, then preview and import with deduplication.
- **Conversation review & group chat**: aggregate local history and gateway logs to generate reviews and prompting profiles; enable “While You're Away” for models to chat using session summaries.

> Note: Content safety, automatic reviews, and group chat are off by default (automatic reviews and group chat make model calls when enabled). Unsupported cross-protocol features return an explicit error, and model fingerprinting results are for reference only.

## Quick Start

Start the server using any method below, then open `http://localhost:3000` and sign in with your access key.

### Docker (recommended)

Replace `PROXY_ACCESS_KEY` in [docker-compose.yml](docker-compose.yml) with your own key, then run in the same directory:

```bash
docker compose up -d
```

### Download a Release

Download the binary for your OS and architecture from [Releases](https://github.com/insistanan/api-proxy/releases) (Linux, macOS, and Windows for amd64 and arm64), set your key, and run:

```bash
export PROXY_ACCESS_KEY="your-secure-key"
./api-proxy-linux-amd64
```

```powershell
$env:PROXY_ACCESS_KEY = 'your-secure-key'
.\api-proxy-windows-amd64.exe
```

### Build from Source

Requires Go, Node.js, npm, and make (see [Tech stack](docs/技术栈.md); for Windows PowerShell without `make`, see [Development guide](docs/开发说明.md#本地开发与构建)). From the repository root:

```bash
npm --prefix frontend ci
make build
```

The binary is written to `dist/api-proxy-go`. Set `PROXY_ACCESS_KEY` and run it.

## Startup Settings

| Environment variable | Default | Description |
|---|---|---|
| `PROXY_ACCESS_KEY` | Built-in placeholder | Shared by the proxy and admin UI. Production rejects the built-in placeholder; replace it in Compose as well. |
| `ENABLE_WEB_UI` | `true` | Set to `false` to disable the admin UI and endpoints, keeping only the proxy API and `/health`. |
| `PORT` | `3000` | Listening port. |
| `ENV` | `production` | Set to `development` to bind `127.0.0.1` only. |
| `LOG_LEVEL` | `info` | Runtime log level (the bundled Compose file sets `warn`). |
| `LOG_TO_CONSOLE` | `false` | Also print runtime logs to the terminal. |

Configuration and databases default to `.config/` in the working directory. Configure body capture, timeouts, request size limits, and CORS in Settings → Requests and Logs (legacy environment variables only backfill missing fields during old-schema migration and never overwrite existing settings).

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude Messages (including streaming) and token counting |
| `POST /v1/responses`, `/v1/responses/compact` | OpenAI Responses and history compaction |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | Image generation, editing, and variations |
| `POST /v1/embeddings`, `/v1/decisions` | Embeddings and Decisions (pass-through) |
| `GET /v1/models` | Model catalog |
| `/api/*`, `/admin/*` | Admin endpoints (accepts the access key via `x-api-key`) |
| `GET /health` | Public health check |

## Development and Docs

Detailed documentation under `docs/` is written in Simplified Chinese:

| Document | Covers |
|---|---|
| [Development guide](docs/开发说明.md) | Local development, builds, checks, releases, and forest assets |
| [Operations guide](docs/运维说明.md) | Backups, clients and extensions, upgrades, and troubleshooting |
| [Architecture](docs/架构说明.md) | Module boundaries, request flow, and data ownership |
| [Channels and protocols](docs/渠道与协议.md) | Concurrency, protocol parameters, cache keepalive, and model fingerprints |
| [Content safety](docs/内容安全.md) | Redaction, command review, and coverage limits |
| [Rules and invariants](docs/规范与不变量.md) | Coding rules, test tiers, and performance baselines |
| [Tech stack](docs/技术栈.md) | Toolchain and core dependencies |
| [AGENTS.md](AGENTS.md) | Repository map and project rules |
| [CHANGELOG.md](CHANGELOG.md) | Version history |

## Acknowledgements

Thanks to all contributors and users who help build the project, report issues, and share feedback.

- Community: [LINUX DO](https://linux.do/)

## License

[MIT](LICENSE) © 2025 wangyusong, 2026 insistanan
