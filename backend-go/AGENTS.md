# 后端约定

改后端代码前读[规范与不变量](../docs/规范与不变量.md)；改请求流程时读[架构说明](../docs/架构说明.md)。

## 入口

| 路径 | 职责 |
|---|---|
| `cmd/server/` | 服务入口；main.go 管理进程启动，cli_logs.go 提供 logs 查询子命令，app.go 装配依赖，client_translation.go 适配内部模型调用，app_routes.go 注册路由，app_lifecycle.go 管理停机 |
| `cmd/stream_verify/` | 独立 SSE 与用量验证工具 |
| `webassets.go` | 嵌入前端资源，必须留在 module 根目录 |

## internal 模块

| 目录 | 职责与主要子包 |
|---|---|
| `api/` | 代理与管理 HTTP 接入、SSE 写回；`api/admin/` 按业务域分包，`api/admin/shared` 放跨管理子包协作，`api/common` 放跨 API 子包共用能力；端点负责协议交付，纯转换留在 protocol |
| `proxycore/` | 统一请求编排、上游尝试、故障转移与日志策略；context.go 定义强类型状态与交付端口，protocol.go 接收已认证请求 |
| `clients/` | 客户端配置与文件操作、工具版本探测、插件后台任务；HTTP 入口统一在 api/clients，协同服务在下方子包中 |
| `management/` | 管理支撑：channelcrud、modelcatalog、modelfingerprint（指定上游采样、后台任务与指纹评分）、modelsuggestions（渠道编辑页的模型建议库）、forest（成长、连续森林场景、生态与自动休息提醒） |
| `insights/` | 对话素材抽取、复盘队列、提问画像与群聊调度；`store.go` 管迁移与游标，`service.go` 管任务生命周期，`prompts/` 保存提示词；模型调用由 `cmd/server/insights*.go` 注入；业务规则见[对话复盘与群聊设计](../docs/对话复盘与群聊设计/方案.md) |
| `orchestration/` | scheduler、circuit、cachekeepalive（会话缓存保活）、proxy、urlhealth |
| `protocol/` | converters、providers、prompt（无状态缓存断点与 Copilot 载荷转换）、sse（结构化 SSE 事件编码）、contract、schema、codec、items、tokenusage、visionmedia、types |
| `safety/` | sensitive、llmgate、pipeline、bodyfilter、mediasanitizer、visionlayer、imagecompress（历史图片压缩） |
| `dialogue/` | session、conversation、prompt（rectifier 做 thinking 整流；cacheinject、copilotopt 转发 protocol/prompt）、`dialogue/internal/syncstate`（会话锁） |
| `storage/` | logger、logbody、metrics、sqlitedb、atomicfile、usageledger |
| `infra/` | config（加载、校验、热重载与渠道字段分域）、conversion（协议构建所需的窄选项）、httpclient、upstreamreq、upstreamcontrol（共享准入、冷却与上游身份）、availability、middleware、utils |

`api/` 子包登记：

| 子包 | 职责 |
|---|---|
| `api/messages`、`api/responses`、`api/chat`、`api/gemini`、`api/images` | 五类编排协议入口 |
| `api/embeddings`、`api/decisions` | 原样透传 |
| `api/admin/` | 管理 API 的业务域子包 |
| `api/admin/{conversations,extensions,forest,insights,logs,security,settings,usage}` | 对应业务域的管理接口 |
| `api/channels`、`api/modelapi` | 渠道与模型接口；`api/channels/crud` 承担渠道编辑和探测 HTTP 入口 |
| `api/clients` | Claude Code、Codex、OpenCode、DSH、pi-agent 配置，全局提示词、MCP、本机会话、插件、Skills、版本与技能翻译 HTTP 入口；服务及回调由 cmd/server 注入 |
| `api/system` | 健康检查、前端资源、诊断和管理台代理模型列表 |
| `api/streams` | 跨协议响应体转发、SSE 交付与生命周期处理 |
| `api/streams/messages` | Messages 专用事件、usage、推理累积与流式日志 |
| `api/common` | 鉴权后的代理适配、类型化 HTTP 请求状态、Provider 构建与安全错误交付 |

| 客户端子包 | 职责 |
|---|---|
| `clients/filetxn` | 文件身份、修订与提交 |
| `clients/piagent` | pi-agent 配置 |
| `clients/mcpsync` | 统一 MCP 列表与停用快照，读写各客户端原生 MCP 配置 |
| `clients/skills` | 安装、上游来源与目标所有权 |
| `clients/extensions` | Skills 目录迁移与恢复 |
| `clients/agentpaths` | 后端本机 Agent 目录解析与路径归属 |
| `clients/history` | 五类本机会话的扫描、消息归一、分页读取与删除恢复 |
| `clients/plugins` | 原生插件目录、市场与包操作；后台任务由 clients.PluginManager 管理，cmd/server 装配并登记停机等待 |

## 依赖边界

Go 子目录就是独立包。职责和依赖方向明确时才拆包；同一职责优先按文件组织。

非 API、middleware 与 cmd/server 包禁止导入 Gin；protocol 禁止直接导入完整渠道配置和 dialogue。转换选项经 `infra/conversion` 投影，会话读取、链缓存和回填租约通过窄接口注入；边界由根目录 `arch_test.go` 守卫，违规白名单为空。
