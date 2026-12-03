# api-proxy 重构执行 TODO

本清单与 [重构方案计划.md](重构方案计划.md) 一一对应。

**维护规则**：
- 每完成一项，将 `- [ ]` 更新为 `- [x]`，并同步更新下方进度表和执行记录；
- 每个 Phase 结束后必须通过 `node scripts/check.mjs` 全量门禁。

## 总体进度

| 阶段 | 内容 | 状态 |
|---|---|---|
| Phase 0 | 命名收敛与工作区整理 | 已完成 |
| Phase 1 | 激进测试清理与收敛 | 已完成 |
| Phase 2 | 全仓后端架构边界守卫（含存量白名单） | 已完成 |
| Phase 3 | 斩断底层反向依赖（L0 / L1 / L2） | 已完成 |
| Phase 4 | HTTP 入口收口至 `internal/api/` 与清零非接入层 `gin` | 已完成（P4-1 ~ P4-10 全量门禁通过） |
| Phase 5 | `UpstreamConfig` 拆分、CI/Lint 补全与文档终态同步 | 已完成（P5-1 ~ P5-6 全量门禁通过） |

---

## Phase 0：命名收敛与工作区整理

- [x] **P0-1**：核对并清理 `README.md`、`README-en.md`、Dockerfile、`docker-compose.yml`、`.github/workflows/*` 与前端标题中的 `claude-proxy` 旧名残留，统一为 `api-proxy`。
- [x] **P0-2**：核对 `.gitignore` 对本机临时目录（`临时/`、`temp/`、`.screenshots/`、`.playwright-mcp/`）的忽略规则，确保工作区零误入仓风险。
- [x] **P0-3**：运行 `node scripts/check.mjs`，确认基线全量门禁通过（顺手修复了上一提交遗留的 4 处 gofmt、`request_input_test.go`、前端 `identityPatternsText` 导出、`mdi-circle-small` 注册与 ESLint 事件名告警）。

---

## Phase 1：激进测试清理与收敛

### 1.1 慢测试与跳过测试治理
- [x] **P1-1**：核查 3 个含 `t.Skip` 的 Go 测试文件（移除 `infra/httpclient/dialer_test.go`；保留 `api/admin/extensions/git_test.go` 无 git 环境跳过与 `storage/atomicfile/atomicfile_test.go` Windows POSIX 权限位跳过说明）。
- [x] **P1-2**：清理/改造含 `time.Sleep` 的 Go 测试文件（裁撤 4 个含真实休眠的碎片文件，改造 `safety/llmgate/llmgate_test.go` `TestCallTimeout` 改为 `release` 通道即时解除阻塞；其余 5 处均为 `testing/synctest` 虚拟时钟，fsnotify/短轮询保留最小等待）。

### 1.2 后端重灾包激进精简（裁撤碎片/重复/白盒绑定测试）
- [x] **P1-3**：精简 `backend-go/internal/proxycore` 测试（26 → 8 个主题契约文件，保留主流程、failover、兼容重试、准入、生命周期与健康核心不变量）。
- [x] **P1-4**：精简 `backend-go/internal/infra/config` 测试（24 → 7 个主题文件，清除 `review_contract_test.go`、`config_images_extra_test.go` 等补丁文件）。
- [x] **P1-5**：精简 `backend-go/internal/infra/{httpclient,upstreamreq,middleware}` 测试（18 → 5 文件）。
- [x] **P1-6**：精简 `backend-go/internal/protocol/providers` 与 `converters` 测试（37 → 13 文件）。
- [x] **P1-7**：精简 `backend-go/internal/protocol/{codec,items,tokenusage,types,contract,visionmedia,sse}` 测试（28 → 10 文件）。
- [x] **P1-8**：精简 `backend-go/internal/safety/*` 测试（37 → 15 文件，保留脱敏还原、跨会话隔离、命令阻断与图片理解层核心不变量）。
- [x] **P1-9**：精简 `backend-go/internal/orchestration/*`、`dialogue/*`、`storage/*` 测试（64 → 25 文件）。
- [x] **P1-10**：精简 `backend-go/internal/api/*`、`clients/*`、`management/*`、`cmd/server` 测试（103 → 36 文件）。

### 1.3 前端测试激进精简与阶段验收
- [x] **P1-11**：清理 `frontend/src` 中的低价值微单测（59 文件 / 4,658 行 → 24 文件 / 3,246 行，182 个核心测试全过）。
- [x] **P1-12**：运行 `node scripts/check.mjs` 全量门禁通过。Go 测试由 `336 文件 / 52,302 行 / 1,344 用例` 收敛至 `123 文件 / 32,844 行 / 815 用例`（文件数 -63.4%）。

---

## Phase 2：全仓后端架构边界守卫（基线止血）

- [x] **P2-1**：在 `backend-go/arch_test.go` 建立统一的 Go AST 架构守卫测试，硬编码校验 L0→L4 依赖矩阵、非 L4 禁 `gin`、SQLite 驱动隔离、核心代理域与外围生态域零交叉、L2/L3 子域边界。
- [x] **P2-2**：为当前存量 87 条违规边录入显式 `knownArchViolations` 基线，并启用“过期条目强制报错”机制（确保白名单只减不增）。
- [x] **P2-3**：移除原局部重复 AST 扫描测试（`orchestration/proxy/proxy_test.go`、`safety/pipeline/hook_pipeline_test.go`），由全局 `backend-go/arch_test.go` 统一护航。
- [x] **P2-4**：运行 `node scripts/check.mjs` 验证全仓架构守卫生效。

---

## Phase 3：斩断底层反向依赖（扶正 L0 / L1 / L2）

- [x] **P3-1**：将 `orchestration/upstreamcontrol` 下沉为 L1 基础设施包 `infra/upstreamcontrol`（仅依赖 L1 `infra/upstreamreq`），彻底解除 `infra/config`、`infra/httpclient`、`dialogue/session`、`protocol/providers` 对 `orchestration` 的 10 条反向依赖。
- [x] **P3-2**：将 `orchestration/availability` 下沉为 L1 基础设施包 `infra/availability`（仅依赖 L1 `infra/upstreamreq`），彻底解除 `storage/logger` 与 `storage/metrics` 对 `orchestration` 的 3 条反向依赖。
- [x] **P3-3**：在 `infra/httpclient/send.go` 引入 `AdmissionEvent` 回调钩子（`SetAdmissionEventObserver`），由 `storage/logger/admission_observer.go` 订阅写入流量日志，消除 `infra/httpclient -> storage/logger`。
- [x] **P3-4**：将 `infra/cli/logs.go` 迁出 `infra` 归入 `cmd/server/cli_logs.go`，消除 `infra -> storage/logger`。
- [x] **P3-5**：移除 `infra/upstreamreq/headers.go` 对 `gin` 的依赖及包装函数 `PrepareUpstreamHeaders`，全部 7 处 API 调用方统一切换为标准 `http.Header` 入口 `PrepareUpstreamHeadersFromHeader`。
- [x] **P3-6**：随着 `dialogue/session/response_chain.go -> orchestration/upstreamcontrol` 消除，`orchestration` 与 `dialogue` 间双向耦合已彻底断开为严格单向 `orchestration -> dialogue`（由 `arch_test.go` 锁定 `dialogue -> orchestration` 零导入）。
- [x] **P3-7**：同步更新 `backend-go/AGENTS.md` 目录登记，削减 `backend-go/arch_test.go` 白名单（87 → 73 条，L1→L2 / `storage→orchestration` / `dialogue→orchestration` / `protocol→orchestration` / `infra` gin 全部清零），`node scripts/check.mjs` 全量验证通过。

---

## Phase 4：HTTP 入口收口至 `internal/api/` 与清零非接入层 `gin`

### 4.1 `clients/` HTTP 入口迁移
- [x] **P4-1**：创建 `backend-go/internal/api/clients/`，登记到 `backend-go/AGENTS.md`（目录门禁尚未执行）。
- [x] **P4-2**：将 `internal/clients/` 根包 16 个 `[GIN]` 文件的 HTTP Handler 拆分迁入 `internal/api/clients/`，纯业务逻辑与文件编辑留在 `internal/clients/`：
  - 客户端配置类：`claude_code.go`, `codex.go`, `codex_models.go`, `dsh.go`, `opencode.go`, `pi_agent.go`, `agentprompt.go`, `file_result.go`, `toolversion.go`
  - 拓展与历史类：`mcp.go`, `skills.go`, `skills_remote.go`, `skills_updates.go`, `skill_translation.go`, `local_history.go`, `plugin_manager.go`
  - 首批已迁入 `local_history.go`、`plugin_manager.go` 与 `toolversion.go` 的 HTTP 部分（3/16）；插件任务状态、取消与停机等待保留在 `clients.PluginManager`，工具版本探测与缓存保留在 `clients`。新增任务生命周期与路由鉴权契约测试，尚未执行。
  - 第二批迁入 `agentprompt.go`、`claude_code.go`、`codex.go`、`codex_models.go`、`dsh.go`、`mcp.go`、`opencode.go` 与 `skill_translation.go` 的 HTTP 部分，累计 11/16；配置编辑与任务处理改为结构化参数和结果。第三批已补齐 `pi_agent.go`、`skills.go`、`skills_remote.go`、`skills_updates.go` 与 `file_result.go`，累计 16/16；服务保留文件修订、后台任务、互斥与错误语义。
- [x] **P4-3**：更新 `cmd/server/app.go` 与 `cmd/server/app_routes.go` 的路由装配，确认 `clients -> api/common` 反向依赖彻底清零。
  - 首批三组入口改由装配层创建服务并注入 `api/clients`；`ReadLimitedBody` 下沉至 `infra/httpclient`，两处 `clients -> api/common` 依赖均已移除。当时静态核对架构白名单由 73 减至 68 条；其余入口已在后续批次补齐，门禁未执行。
  - 第二批通过 `setupClientAPI` 接线；MCP 服务由装配层创建，技能翻译的模型适配迁入 `cmd/server/client_translation.go`，错误脱敏通过回调注入。三条 `clients -> orchestration/safety` 依赖清零，白名单累计 73→57（静态核对）；新增公开编辑服务的修订冲突、字段保留、翻译脱敏及路由契约测试；原 Codex 模型目录测试改为直接验证服务和错误类型，移除迁移前的 Handler 调用，尚未运行。

### 4.2 清零 `protocol` / `safety` / `management` / `storage` 中的 `gin` 与副作用
- [x] **P4-4**：清除 `internal/protocol/providers/` 7 个文件（`claude.go`, `gemini.go`, `openai.go`, `provider.go`, `responses.go`, `responses_context.go`, `responses_messages.go`）对 `gin` 的依赖，统一收敛为纯 `RequestInput -> RequestOutcome`。
- [x] **P4-5**：解耦 `internal/protocol/{providers,converters}` 对完整 `infra/config.UpstreamConfig` 与 `dialogue` 缓存副作用的直接依赖（改为窄选项结构与显式回调/接口）。
- [x] **P4-6**：清除 `storage/logger/logger.go`（1 文件）与 `management/channelcrud/{channelcrud.go,ping.go}`（2 文件）对 `gin` 的依赖。
- [x] **P4-7**：清除 `safety/pipeline/{cmd_gate_stream.go,hooks_stream.go}`（2 文件）与 `safety/visionlayer/*`（4 文件）对 `gin` 的依赖，改为标准 `context.Context` + 显式参数。

### 4.3 `proxycore` 强类型上下文收敛与白名单清零
- [x] **P4-8**：在 `internal/proxycore/` 引入强类型请求上下文结构（`RequestState` / `ProxyContext`），替代分散的 31 处 `c.Set` 与 41 处 `c.Get*` 字符串键。API 只以一个固定键保存类型化 HTTP 状态容器，核心状态不使用字符串键；安全绑定显式要求请求上下文，保留取消传播。
- [x] **P4-9**：将 `proxycore/`（23 文件）中的 HTTP 边界适配收口到 `internal/api/`，使 `proxycore` 彻底脱离 `gin` 导入。
- [x] **P4-10**：`arch_test.go` 违规白名单清零，全量验证通过。
  - 首次门禁暴露 `proxycore` 交付端口缺少原始字节写出方法（`r.Context.Data`）：为 `ResponsePort` 增加 `Data(int, string, []byte)`，并在 `api/common` 与测试替身中实现。
  - 路由契约测试原先断言 `/api` 客户端分组仅有 33 条路由，与实际 62 条不符：改为断言关键路由均已注册，并对分组内全部路由逐一验证返回 401，避免硬编码路由数量的脆弱断言。
  - `git add` 全部改动后 `node scripts/check.mjs` 全量通过（gofmt / go vet / go test / 前端类型检查 / 182 个前端单测 / ESLint / 暂存区隔离构建）。

---

## Phase 5：配置模型收敛、工程护栏补全与文档终态同步

- [x] **P5-1**：按域拆解 `infra/config.UpstreamConfig` 与 `UpstreamUpdate`：新增 `config_upstream_domains.go`，以匿名内嵌的 `UpstreamIdentity` / `UpstreamScheduling` / `UpstreamModelRouting` / `UpstreamImages` / `UpstreamEmbeddings` / `UpstreamVision` / `UpstreamReasoning` / `UpstreamKeepalive` 及对应 `UpstreamUpdate*` 镜像承载原平铺字段。字段访问与 JSON 键完全不变，配置文件与前端契约零改动；约 200 处结构体字面量改为按域嵌套形式。
- [x] **P5-2**：拆分前端最重的 5 个视图组件（`ConversationsView.vue`、`BlockedLogsView.vue`、`PiAgentView.vue`、`ChannelDetailedForm.vue`、`SettingsView.vue`）的表格/表单子区块。
  - `ChannelDetailedForm`（723 → 464 行）：拆出 `ChannelConversationSection`、`ChannelAdvancedSection`、`ChannelImagesExtraParams` 三个同目录子组件，仍共享 `useChannelModal` 编辑器。
  - `PiAgentView`（791 → 565 行）：拆出 `PiAgentProviderList`、`PiAgentModelSettingsCard`、`PiAgentProviderEditor`；编辑草稿类型收敛到 `utils/piAgentDraft.ts`，供应商编辑仍由视图持有状态。
  - `BlockedLogsView`（842 → 427 行）：拆出 `BlockedLogsFilters`、`BlockedLogsTable`、`BlockedLogDetailDialog`；标签与展示格式化集中到 `blockedLogPresentation.ts`。
  - `ConversationsView`（863 → 509 行）：拆出 `ConversationToolbar`、`ConversationTable`、`ConversationDetailDialog`；展示格式化集中到 `utils/conversationPresentation.ts`。
  - `SettingsView`（717 → 327 行）：把内容安全表单拆为 `ContentSafetySettingsSection`，闸门渠道加载、校验与高级规则编辑随表单内聚；网络、外观、导出与导航保留在视图。
  - 拆分只移动模板与展示逻辑，全部状态、请求、对话框编排仍留在原视图，现有单测断言未改动；前端 `vue-tsc`、182 个单测与 ESLint 0 告警通过。
- [x] **P5-3**：新增 `.github/workflows/ci.yml`，在 PR 与 `main` 分支 push 时自动执行 `node scripts/check.mjs`（Node / Bun / Go 版本均取自仓库版本文件，并安装固定版本 `golangci-lint`）。
- [x] **P5-4**：收敛 `backend-go/.golangci.yml` 为精简实用规则（保留 standard + misspell，关闭与仓库全局配置风格冲突的 `gochecknoglobals`，排除中文专名错误串的 `ST1005`），并接入 `scripts/check.mjs`；修复存量 15 条新增 lint 问题后 `golangci-lint run` 为 0 issues。
- [x] **P5-5**：同步更新 `AGENTS.md`、`backend-go/AGENTS.md`、`docs/架构说明.md`、`docs/规范与不变量.md`，确保文档、代码与架构守卫 100% 对齐。
  - `backend-go/AGENTS.md` 登记 `infra/config` 的按域文件与“JSON 与字段访问不变”约定；`docs/架构说明.md` 在配置保存与恢复中补充同一事实。
  - `docs/规范与不变量.md` 新增“架构护栏 / 工程门禁”两条不变量：`arch_test.go` 白名单为空，`check.mjs` 为唯一全量门禁且 CI 复用。
  - 根 `AGENTS.md`、`docs/开发说明.md` 已在 P5-1/P5-3/P5-4 阶段更新，无需重复改动。
- [x] **P5-6**：执行最终全量门禁 `node scripts/check.mjs`，验证全部项收官。
  - 后端源码跟踪、行尾、目录登记、gofmt、go vet、`golangci-lint`（0 issues）、go test、前端类型检查、182 个单测、ESLint 与暂存区隔离构建全部通过。

---

## 执行记录

| 日期 | 完成项 | 简要说明 |
|---|---|---|
| 2026-12-03 | P0-1 ~ P0-3 | 清理 README 中旧名残留、补齐 `.gitignore` 中 `/.screenshots/`，修复前次提交遗留的 gofmt/测试/前端 lint 项，工作区基线全绿 |
| 2026-12-03 | P1-1 ~ P1-12 | 激进测试精简完成：Go 测试 336→123 文件（-63.4%）、52,302→32,844 行；前端测试 59→24 文件（-59.3%），修复 `llmgate` 超时单测阻塞，`check.mjs` 全量通过 |
| 2026-12-03 | P2-1 ~ P2-4 | 新建全仓 Go AST 架构守卫 `backend-go/arch_test.go`（锁定 87 条存量基线，只减不增），移除 2 处局部重复依赖测试，`check.mjs` 全量通过 |
| 2026-12-03 | P3-1 ~ P3-7 | `upstreamcontrol`/`availability` 下沉至 `infra/`、`httpclient` 改回调解耦 `logger`、`cli/logs` 归入 `cmd/server`、`upstreamreq` 清零 `gin`，`arch_test.go` 基线 87→73，L0/L1/L2 反向依赖清零，`check.mjs` 全量通过 |
| 2026-12-03 | P4-1；P4-2 / P4-3 首批 | 本机会话、插件管理和工具版本 HTTP 入口迁入 `api/clients`，插件后台任务留在无 Gin 的 `clients.PluginManager`；响应体限长读取下沉，清零 `clients -> api/common`，白名单 73→68（静态核对）。已补任务取消、恢复结果、停机等待及路由鉴权契约测试；按执行边界未运行测试、构建或门禁 |
| 2026-12-03 | P4-2 / P4-3 第二批 | 配置、模型目录、全局提示词、MCP、技能翻译入口迁入 `api/clients`，累计 11/16；编辑服务保留修订核对及部分提交错误类别，翻译模型调用与脱敏通过装配层注入，三条外围到核心依赖清零，白名单累计 73→57（静态核对）。已补服务和路由契约测试；未运行测试、构建或门禁 |
| 2026-12-03 | P4-2 ~ P4-9；P4-10 代码部分 | 客户端入口 16/16 迁移完成；protocol 清除 Gin、完整配置与 dialogue 直接依赖；渠道 CRUD 与安全错误写回归入 API；proxycore 使用强类型状态和交付端口；白名单清零。已完成格式与静态导入核对，测试、构建和全量门禁未执行，P4-10 验证保持未完成。 |
| 2026-12-03 | P4-10 | 补充 `ResponsePort.Data` 原始字节写出能力并修复路由契约测试的脆弱路由计数断言；`node scripts/check.mjs` 全量门禁通过，Phase 4 验收完成 |
| 2026-12-03 | P5-3 / P5-4 | 新增 PR 与 `main` push 的 `ci.yml`（复用全量门禁）；`golangci-lint` 接入 `check.mjs`，修复 15 条新增 lint 问题并收敛规则，lint 为 0 issues；同步更新开发说明与根 AGENTS.md |
| 2026-12-03 | P5-1 | 新增 `config_upstream_domains.go`，以匿名内嵌拆分 `UpstreamConfig` / `UpstreamUpdate` 的 60+ 平铺字段；字段访问与 JSON 契约不变，约 200 处结构体字面量按域改写；`node scripts/check.mjs` 全量通过 |
| 2026-12-03 | P5-2 | 5 个重型前端视图拆分完成（723/791/842/863/717 → 464/565/427/509/327 行），新增 12 个子组件与 2 个展示工具模块；状态与请求仍留在原视图，现有 182 个单测、`vue-tsc` 与 ESLint 全绿 |
| 2026-12-03 | P5-5 / P5-6 | 文档与架构守卫、门禁脚本对齐（配置分域、白名单为空、`check.mjs` 唯一门禁）；最终 `node scripts/check.mjs` 全量通过，Phase 5 收官 |
