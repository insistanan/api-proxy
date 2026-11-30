# api-proxy

api-proxy is a self-hosted LLM API gateway that manages upstream channels, converts protocols, handles failover, and checks content for sensitive data and dangerous commands. The web admin UI is embedded in the Go application, so deployment requires a single executable.

[中文](README.md) | Current version: see [VERSION](VERSION)

> Note: the detailed documentation under `docs/` is maintained in Chinese.

## Features

- **Protocol support**: accepts Claude Messages, OpenAI Responses, OpenAI Chat, Gemini, and Images requests. Conversion is limited by the selected entry point and upstream capabilities. Embeddings and Decisions have separate pass-through endpoints. Images can use native Images API or Responses image-generation upstreams, with operations limited by the upstream protocol.
- **Channel scheduling**: tries channels by pool and configuration order, supports failover and circuit breakers, and lets healthy channels temporarily take priority within their pool. Requests sharing a URL, upstream protocol, and API key share concurrency slots and a FIFO queue. Retries respect 429 cooldowns and request budgets. Scheduling also manages multiple BaseURLs and session affinity.
- **Client setup**: configuration pages for Claude Code, Codex (the GPT page), OpenCode, pi-agent, and DSH help connect each client to the proxy and configure client disguise versions.
- **Content security**: disabled by default through a dedicated master switch. Once enabled, configure detection rules and choose blocking or reversible redaction. AI and manual command review are separate options; redaction mappings use AES-256-GCM.
- **Logs and metrics**: tracks metrics by channel and model. Request and system logs are stored in SQLite and can also be queried through the CLI. Interception records are grouped by session.
- **Usage journal and forest**: an independent ledger records new usage after activation. A yearly calendar and daily receipts accompany trees grown from reported usage, active focus, and confirmed rest. Clearing request logs keeps the journal intact.
- **Extensions**: revision checks protect client file edits. Skills supports per-skill update checks, distribution, and Git backups with a change preview. Batch translation supports cancellation, and MCP discovery reads native client configurations.
- **Deployment**: the Vue 3 admin UI is embedded via `go:embed`. One port, 3000 by default, serves both the proxy API and the web UI.

## Quick Start

### Docker (recommended)

Set your own `PROXY_ACCESS_KEY` in [docker-compose.yml](docker-compose.yml), then run:

```bash
docker compose up -d
```

Open `http://localhost:3000` to use the admin UI.

| Variable | Description |
|---|---|
| `PROXY_ACCESS_KEY` | Shared by the proxy and admin UI. Production requires a custom key and rejects the public example |
| `ENABLE_WEB_UI` | `true` (default) all-in-one mode / `false` API-only mode |
| `PORT` / `ENV` | Default: port 3000 in production. `ENV=development` binds to `127.0.0.1` |
| `LOG_LEVEL` / `LOG_TO_CONSOLE` | Log level (default info) and console logging (default false) |

Configuration and databases default to `./.config` under the working directory. Manage logging, timeouts, and CORS in Settings. Changing the log database path or metrics persistence requires a restart. Saved settings take precedence over legacy environment variables. See the [development guide](docs/开发说明.md#docker) for Docker builds.

### Download a Release

Download the executable for your platform from [Releases](../../releases). Linux, macOS, and Windows builds are available for amd64 and arm64. Set your access key, start the application, and open `http://localhost:3000` in a browser for the admin UI.

### Build from Source

Local builds require Go, Node.js, npm, and make. See the [toolchain](docs/技术栈.md) for versions and the [development guide](docs/开发说明.md#常用命令) for PowerShell commands.

```bash
npm --prefix frontend ci
make build
```

The executable is written to `dist/api-proxy-go`.

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude Messages protocol |
| `POST /v1/responses` (incl. `/compact`) | OpenAI Responses protocol |
| `POST /v1/chat/completions` | OpenAI Chat protocol |
| `POST /v1/images/{generations,edits,variations}` | Images protocol |
| `POST /v1beta/models/*` | Gemini protocol |
| `POST /v1/embeddings`, `/v1/decisions` | Pass-through endpoints |
| `GET /v1/models` | Model catalog |
| `/api/*` | Admin API (requires the access key via the `x-api-key` header) |
| `/health` | Health check (public; used by the Docker HEALTHCHECK) |

Images channels support either native **Images API** or **Responses API** upstreams. Responses image generation requires a `responsesModel` main model; the client model and mappings select the image-generation tool model. JSON and SSE results are converted to Images format with `b64_json`. Hosted image URLs and variations require a native Images API channel.

## Documentation

| Document | Contents |
|---|---|
| [docs/开发说明.md](docs/开发说明.md) | Environment setup, commands, quality gate, release flow, Docker deployment |
| [docs/架构说明.md](docs/架构说明.md) | Architecture diagrams, request flow, scheduling, data storage, auth model |
| [docs/规范与不变量.md](docs/规范与不变量.md) | Code conventions and key invariants |
| [docs/技术栈.md](docs/技术栈.md) | Dependencies and toolchain overview |
| [个人森林与用量手账](docs/个人森林与用量手账方案.md) | Growth rules, usage accounting, and timers |
| [前端设计系统与主题](docs/前端设计系统与主题.md) | Theme controls, frontend structure, components, and styling |

For the full version history see [CHANGELOG.md](CHANGELOG.md) (Chinese).

## Contributing

Start with [AGENTS.md](AGENTS.md). Run `npm run check` (or `make check`) before committing.

## License

[MIT](LICENSE) © 2025 wangyusong, 2026 insistanan
