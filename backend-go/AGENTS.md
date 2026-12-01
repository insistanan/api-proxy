# 后端约定

改后端代码前读[规范与不变量](../docs/规范与不变量.md)；改请求流程时读[架构说明](../docs/架构说明.md)。

## 入口

| 路径 | 职责 |
|---|---|
| `cmd/server/` | 服务入口；main.go 管理进程启动，app.go 装配依赖，app_routes.go 注册路由，app_lifecycle.go 管理停机 |
| `cmd/stream_verify/` | 独立 SSE 与用量验证工具 |
| `webassets.go` | 嵌入前端资源，必须留在 module 根目录 |

## internal 模块

| 目录 | 职责与主要子包 |
|---|---|
| `api/` | 代理与管理 HTTP 接入、SSE 写回；`api/admin/` 按业务域分包，`api/admin/shared` 放跨管理子包协作，`api/common` 放跨 API 子包共用能力；端点负责协议交付，纯转换留在 protocol |
| `proxycore/` | 统一请求编排、上游尝试、故障转移与日志策略；入口 protocol.go |
| `clients/` | 客户端配置接口与文件操作；协同服务在下方子包中 |
| `management/` | 管理支撑：channelcrud、modelcatalog、modelfingerprint（指定上游采样、后台任务与指纹评分）、forest（成长、岛屿与计时） |
| `orchestration/` | scheduler、circuit、upstreamcontrol、availability、cachekeepalive（会话缓存保活）、proxy、ratelimit、urlhealth |
| `protocol/` | converters、providers、contract、schema、codec、items、tokenusage、visionmedia、types |
| `safety/` | sensitive、llmgate、pipeline、bodyfilter、mediasanitizer、visionlayer |
| `dialogue/` | session、conversation、prompt、routing（intent / semantic） |
| `storage/` | logger、logbody、metrics、sqlitedb、atomicfile、usageledger |
| `infra/` | config、httpclient、upstreamreq、middleware、cli、utils |

`api/` 子包登记：

| 子包 | 职责 |
|---|---|
| `api/messages`、`api/responses`、`api/chat`、`api/gemini`、`api/images` | 五类编排协议入口 |
| `api/embeddings`、`api/decisions` | 原样透传 |
| `api/admin/` | 管理 API 的业务域子包 |
| `api/admin/{conversations,extensions,forest,intent,logs,security,settings,usage}` | 对应业务域的管理接口 |
| `api/channels`、`api/modelapi` | 渠道与模型接口 |
| `api/system` | 健康检查、前端资源、诊断和管理台代理模型列表 |
| `api/streams` | 跨协议响应体转发、SSE 交付与生命周期处理 |
| `api/streams/messages` | Messages 专用事件、usage、推理累积与流式日志 |
| `api/common` | HTTP 接入层共用契约与工具 |

| 客户端子包 | 职责 |
|---|---|
| `clients/filetxn` | 文件身份、修订与提交 |
| `clients/piagent` | pi-agent 配置 |
| `clients/mcpsync` | 读取客户端 MCP 配置 |
| `clients/skills` | 安装、上游来源与目标所有权 |
| `clients/extensions` | Skills 目录迁移与恢复 |
| `clients/agentpaths` | 后端本机 Agent 目录解析与路径归属 |
| `clients/history` | 五类本机会话的只读扫描、消息归一与分页读取 |
| `clients/plugins` | 原生插件目录、市场与包操作；后台任务由 clients HTTP 入口装配 |

## 依赖边界

Go 子目录就是独立包。职责和依赖方向明确时才拆包；同一职责优先按文件组织。
