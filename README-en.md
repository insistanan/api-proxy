# api-proxy

api-proxy (claude-proxy before v3.3.0) is a self-hosted LLM API gateway. The API and Vue admin UI share one Go binary and port, with no Node.js or separate database service required at runtime.

[中文](README.md) · [Current version](VERSION) · The detailed docs under `docs/` are in Chinese.

- **Connect to models**: convert chat and image requests where both sides support it. The gateway reports unsupported content and passes Embeddings and Decisions through unchanged.
- **Manage channels**: route by group, with failover, circuit breakers, and session affinity.
- **Protect content**: off by default. Enable blocking or reversible redaction, and optionally use AI and human review for dangerous commands.
- **See usage**: view runtime, request, and interception logs from SQLite in the admin UI, or query request records with `api-proxy logs`. Model fingerprinting is for reference only. Enable the usage journal for a yearly heatmap, daily receipts, and a forest.
- **Set up clients**: configure Claude Code, Codex (the GPT page), OpenCode, pi-agent, and DSH, including client version overrides. Check for updates to Skills, distribute, back up, or translate them, and discover each client's MCP configuration in read-only mode.

## Quick Start

Pick a setup option, then open `http://localhost:3000` and sign in with your access key.

### Docker (recommended)

Replace `PROXY_ACCESS_KEY` in [docker-compose.yml](docker-compose.yml) with your own key, then run this in the same directory:

```bash
docker compose up -d
```

### Download a Release

Get the binary for your OS and architecture from [Releases](https://github.com/insistanan/api-proxy/releases). Linux, macOS, and Windows builds are available for amd64 and arm64. For example:

```bash
export PROXY_ACCESS_KEY="your-secure-key"
./api-proxy-linux-amd64
```

```powershell
$env:PROXY_ACCESS_KEY = 'your-secure-key'
.\api-proxy-windows-amd64.exe
```

### Build from Source

Install Go, Node.js, npm, and make ([version sources](docs/技术栈.md); [Windows PowerShell build](docs/开发说明.md#常用命令)). From the repository root:

```bash
npm --prefix frontend ci
make build
```

The binary is at `dist/api-proxy-go`. Set your access key and run it.

## Startup Settings

| Environment variable | Application default | Purpose |
|---|---|---|
| `PROXY_ACCESS_KEY` | Built-in placeholder | Shared by the proxy and admin UI. Production rejects the built-in placeholder; replace the Compose placeholder yourself. |
| `ENABLE_WEB_UI` | `true` | `false` disables the admin UI and endpoints, leaving the proxy API and health check available. |
| `PORT` | `3000` | Listening port. |
| `ENV` | `production` | `development` listens on `127.0.0.1` only. |
| `LOG_LEVEL` | `info` | Runtime log level. The supplied Compose file sets it to `warn`. |
| `LOG_TO_CONSOLE` | `false` | Also print runtime logs to the terminal. |

Configuration and databases go in `.config/` under the working directory by default. Manage body capture, timeouts, body size limits, and CORS in Settings → Requests and Logs. Saved settings override their legacy environment variables. Restart after changing the log database path or metrics persistence.

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude Messages (including streaming) and token counting |
| `POST /v1/responses`, `/v1/responses/compact` | OpenAI Responses and history compaction |
| `POST /v1/chat/completions` | OpenAI Chat Completions |
| `POST /v1beta/models/*` | Gemini |
| `POST /v1/images/{generations,edits,variations}` | Generate, edit, or make variations of images |
| `POST /v1/embeddings`, `/v1/decisions` | Embeddings and Decisions pass-through |
| `GET /v1/models` | Model catalog |
| `/api/*`, `/admin/*` | Admin endpoints; you can pass the access key in `x-api-key` |
| `GET /health` | Public health check for containers and load balancers |

## Development and Docs

| Document | When to read it |
|---|---|
| [Project introduction](docs/项目介绍.md) | Explore current features and intended users, or share the project with the community |
| [Development guide](docs/开发说明.md) | Local development, troubleshooting, building a container image, or releasing |
| [Architecture](docs/架构说明.md) | How requests travel, how channels are picked, how failures are handled, and where data lives |
| [Rules and invariants](docs/规范与不变量.md) | Rules to follow when changing code |
| [Tech stack](docs/技术栈.md) | Tool and dependency versions |
| [Forest and usage journal](docs/个人森林与用量手账方案.md) | How usage is counted, trees grow, and focus and rest are recorded |
| [Frontend design and themes](docs/前端设计系统与主题.md) | Changing appearance, or maintaining components and themes |
| [AGENTS.md](AGENTS.md) | Repository map and project rules |
| [CHANGELOG.md](CHANGELOG.md) | Version history |

## Acknowledgements

Thanks to all contributors and users who help develop the project, report issues, and share their experiences.

- Community discussion: [LINUX DO](https://linux.do/)

## License

[MIT](LICENSE) © 2025 wangyusong, 2026 insistanan
