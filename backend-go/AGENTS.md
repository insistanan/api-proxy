# 后端约定

改后端前先看[规范与不变量](../docs/规范与不变量.md)与[架构说明](../docs/架构说明.md)；渠道与安全规则分别见[渠道与协议](../docs/渠道与协议.md)、[内容安全](../docs/内容安全.md)。

## 入口

| 路径 | 职责 |
|---|---|
| `cmd/server/` | 服务启动、`logs` 子命令、核心/外围/路由装配与优雅停机 |
| `cmd/stream_verify/` | 独立 SSE 与用量验证工具 |
| `webassets.go` | 嵌入前端静态资源（必须留在 module 根目录） |

## internal 模块

| 目录 | 职责与核心子包 |
|---|---|
| `api/` | 协议与管理 HTTP/SSE 接入；`api/common` 放共用适配，纯协议转换留在 `protocol` |
| `proxycore/` | 统一请求编排、故障转移、强类型状态与日志策略 |
| `clients/` | 客户端配置、工具版本探测、伪装同步与插件任务 |
| `management/` | 管理支撑：`channelcrud`、`modelcatalog`、`modelfingerprint`、`modelsuggestions`、`forest`；`promptlibrary` 负责常用提示词存储与批量导入；`memo` 负责备忘录、待办与磁盘附件；`aisearch` 负责内容分批检索与选择理由 |
| `insights/` | 本机/网关素材抽取、复盘、画像、群聊循环与提示词 |
| `orchestration/` | `scheduler`、`circuit`、`cachekeepalive`、`urlhealth` |
| `protocol/` | `search`、`converters`、`providers`、`prompt`、`sse`、`contract`、`schema`、`codec`、`items`、`tokenusage`、`visionmedia`、`types` |
| `safety/` | `sensitive`、`llmgate`、`pipeline`、`bodyfilter`、`mediasanitizer`、`visionlayer`、`imagecompress` |
| `dialogue/` | `session`、`conversation`、`prompt/rectifier`、`dialogue/internal/syncstate` |
| `storage/` | `logger`、`logbody`、`metrics`、`sqlitedb`、`atomicfile`、`usageledger` |
| `infra/` | `config`、`conversion`、`httpclient`、`upstreamreq`、`upstreamcontrol`、`availability`、`middleware`、`utils` |

### `api/` 子包登记

| 子包 | 职责 |
|---|---|
| `api/messages`、`api/responses`、`api/chat`、`api/gemini`、`api/images` | 五类编排协议入口 |
| `api/embeddings`、`api/decisions` | 保持原生协议的转发入口（按渠道配置改写指定字段） |
| `api/search` | 联网搜索与正文读取、渠道配置及模板预览；转换位于 `protocol/search` |
| `api/admin/` | 分域管理接口（`ai`、`conversations`、`forest`、`insights`、`logs`、`memo`、`promptlibrary`、`security`、`settings`、`usage`、`shared`） |
| `api/channels`、`api/modelapi` | 渠道（含 `api/channels/crud`）与模型目录接口 |
| `api/clients` | 客户端配置、提示词、MCP、本机会话、插件、Skills 与翻译接口 |
| `api/system` | 健康检查、前端资源、诊断与代理模型列表 |
| `api/streams` | 通用响应流转发与 SSE 生命周期（含 `api/streams/messages`） |
| `api/common` | 鉴权后代理适配、类型化请求状态、Provider 构建与安全错误交付 |

### `clients/` 子包登记

| 子包 | 职责 |
|---|---|
| `clients/filetxn` | 文件身份、修订校验与原子提交 |
| `clients/piagent` | pi-agent 配置管理 |
| `clients/mcpsync` | 统一 MCP 列表、停用快照与多客户端同步 |
| `clients/officialskills` | 官方技能资源和私有连接设置 |
| `clients/skills` | Skill 安装、来源追踪与托管所有权 |
| `clients/extensions` | Skills 目录迁移与恢复 |
| `clients/agentpaths` | 本机 Agent 目录解析 |
| `clients/history` | 五类本机会话扫描、分页读取与删除恢复 |
| `clients/plugins` | 原生插件目录、市场与后台任务管理 |

## 依赖边界

- 同一职责优先按文件组织，职责与依赖方向明确时才拆包。
- 仅 `api/`、`infra/middleware` 与 `cmd/server` 允许导入 Gin；`protocol` 禁止导入完整配置和 `dialogue`，所需选项与能力经 `infra/conversion` 及窄接口注入。
- 依赖矩阵由 `backend-go/arch_test.go` 守卫，违规白名单保持为空。
