# 对话复盘与群聊：任务清单

依据见 [方案.md](方案.md)，括号里是对应章节。每完成一项打钩；跨阶段的依赖写在任务后面。

## 0. 准备

- [x] 联网查各模型的二创形象，写头像提示词
- [x] 生成 10 个家族头像，转为 1024px webp（质量 85），放入 `frontend/src/features/groupchat/assets/avatars/`
- [x] 确认方案第 12 节待确认项

## 1. 后端基础

- [x] 日志补子代理身份：`RequestLifecycle`、`SystemLogSummary` 增加 `AgentID`、`ParentAgentID`，`proxycore/protocol.go` 写入，补测试（5.2）
- [x] `arch_test.go` 登记 `insights` 为 L3 和独立外围域（3.1）
- [x] 配置段 `insights`：结构体、默认值、校验、ConfigManager 事务读写、`GET/PUT /api/insights/settings`（11）；已通过配置包、设置接口、服务装配与架构短测试
- [x] 素材库：打开 `.config/insights.db`、建表与补列迁移、`meta` 读写（4.1）；14 张表、版本检查、游标事务读写、启动与停机接入，持久化与迁移回滚测试通过
- [x] 清空素材 / 清空群聊：范围、运行中拒绝、确认串校验（4.2）；两个管理接口已注册，保留游标与每日预算，范围隔离、409、鉴权和失败回滚测试通过
- [x] 协议归一化：messages / responses / chat / gemini 读成统一消息序列（5.4）
- [x] 主人输入过滤规则表与 `filtered_json` 预览（5.5）
- [x] 轮次对齐：重合查找、追加、补全回复、截断与重置判定、幂等（5.6）
- [x] 抽取器 worker：2 分钟周期、游标推进、批事务、`session_models` 统计、标题、子代理排除、压缩请求跳过，登记 `registerWorker`（5.1、5.3、5.7）
- [x] 会话结束判定（空闲 3 小时）与最后一轮回复补全（5.8）
- [x] 模型家族识别（8.2）
- [x] `GET /api/insights/status`

基础验证已通过：素材存储与抽取、日志查询与身份回填、管理接口、服务装配及架构边界测试。此前森林模块 `Store.Scene` 编译阻断已恢复，最新验证记录见文末。

## 2. 内部调用

- [x] `llmgate.Prompt.ExcludedChannels`，自动模式下排除指定渠道（6.1）
- [x] `TextCaller` 实现：历史最多成功渠道 → 排除后编排 → 报错，指定模型优先（6.1）
- [x] 截断检测与 JSON 输出解析（6.1、6.3）
- [x] 可用率排序移植：`buildAvailabilityRows` 移到 `infra/availability` 并导出，新增 `RankRows`，`api/channels` 改为调用（6.5）
- [x] `ImageCaller` 实现：进程内 `ServeHTTP` 调 `/v1/images/generations`，b64 / url 两种返回，格式识别（6.4，依赖待确认项 2）
- [x] `cmd/server/insights.go` 装配与停机登记

## 3. 对话复盘后端

- [x] 提示词文件：复盘单批、复盘汇总、提问画像（13.1–13.3）
- [x] **里程碑：提示词已整理并提供审阅入口，仍为待审阅稿**（方案第 13 节；确认定稿单独列在收尾）
- [x] 复盘任务队列：串行、稳定任务 ID、取消、进度、失败不重试、启动时 interrupted（7.2）
- [x] 分批与 `context_note` 传递、多批汇总（7.2）
- [x] 报告保存与重新复盘失败保留旧报告（7.1、7.4）
- [x] 自动复盘触发：会话结束、≥5 条主人输入、只触发一次（7.3）
- [x] 提问画像：7 份首次生成、每 5 份重写、立即生成（7.5）
- [x] 复盘相关接口：sessions、report、reviews、profile、materials/clear（11）

## 4. 群聊后端

- [x] 提示词文件：摘要、人设、群规、发言、头像提示词（13.4–13.8）
- [x] **里程碑：提示词已整理并提供审阅入口，仍为待审阅稿**（方案第 13 节；确认定稿单独列在收尾）
- [x] 摘要任务：触发条件、增量分批、quote 校验、失败记 `jobs`（9.1、9.2）
- [x] 总开关打开时补做最近 7 天摘要（最多 20 个）（8.1）
- [x] 成员维护：归属、代表模型、显示名与昵称（8.2、8.3）
- [x] 人设任务：3 份首次生成、每 5 份重写、2000 字上限、锁定（9.3）
- [x] 入群系统消息与欢迎轮（8.4、10.3）
- [x] 发言调度：ticker、间隔抖动、活跃期、每日上限、无新素材不发言、手动触发 409（10.1）
- [x] 一轮的组成：选人权重、接话概率、气泡 `visible_at`（10.2）
- [x] 发言调用与掉线消息（10.4、10.5）
- [x] 群聊配图：20 / 80 阈值、占位消息替换、计入上限（10.6）
- [x] 生成头像（8.3）
- [x] 群聊相关接口：messages、members、media、rounds、jobs、clear（11）

## 5. 对话复盘前端

- [x] `types/insights.ts` 与 `features/observability/services/insights-review.ts`
- [x] `RequestLogsView.vue` 加「对话复盘」标签与 `?tab=review&session=` 同步（14.1）
- [x] 会话列表：搜索、筛选、游标分页
- [x] 报告视图：整体评价、亮点、问题卡片、复制优化写法、跳转轮次
- [x] 主人输入视图与「显示被过滤内容」开关
- [x] 任务进度轮询与取消
- [x] 提问画像卡片
- [x] 设置弹层：自动复盘确认、复盘模型、清空素材两步确认
- [x] `SystemLogsPanel.vue` 加「复盘此会话」按钮

## 6. 群聊前端

- [x] 新模块骨架：`features/groupchat`、`eslint.config.js` 的 `featureModules`、`frontend/AGENTS.md` 目录表
- [x] 路由 `/groupchat`、导航项「主人不在家」、`iconMap` 注册图标（14.2）
- [x] 消息区：气泡、系统消息、图片预览、画图占位、自动滚动与新消息提示、加载更早消息
- [x] 轮询 10 秒、页面隐藏暂停、认证代次取消
- [x] 底部禁用输入与「让大家聊几句」
- [x] 成员栏与资料卡（昵称、人设编辑、锁定、生成头像）
- [x] 头像映射与首字母占位
- [x] 设置抽屉：开关确认、间隔、上限、今日用量、失败任务重试、清空群聊
- [x] 空状态

## 7. 收尾

- [x] `getContentType` 补 `.webp`，验证 `/assets/*.webp` 返回 `image/webp`（14.3）
- [x] 后端核心行为回归补齐（15）：抽取与事务、历史渠道两跳、严格输出、取消和重启、自动复盘阈值、画像 7/5 阈值、日记结束补写、成员入群、调度与预算、掉线重试、20/80 配图策略、生图与清空
- [x] 前端核心状态回归补齐（15）：会话 key 编码、筛选分页、旧报告保留、认证切换、消息占位替换与游标、页面隐藏和恢复轮询、上限禁用；完整交互仍待整体走查
- [x] 更新 `backend-go/AGENTS.md`（`insights` 模块、`api/admin/insights`）、`frontend/AGENTS.md`、`docs/架构说明.md`
- [x] 复核整改：人设入 system、复盘/摘要统一脱敏、画像单表状态机、欢迎队列、`cancel_requested` 显式取消、三条后台循环、`/messages` 的 `refresh=1`、前端降频轮询与 `useVisiblePolling`、群聊/复盘组件拆分、画像卡片「还差 N 份」与取消中状态、请求日志未开启提示；补回归测试
- [ ] `node scripts/check.mjs` 通过；当前阻断为并行森林模块的行尾和后端 lint，详见下方验证记录
- [ ] 本地运行整体走查：抽取、手动复盘、自动复盘、启用群聊、成员入群、定时与手动发言、配图、清空；尚未执行真实浏览器及付费模型联调
- [ ] 主人审阅七份提示词并定稿；审阅入口见[方案第 13 节](方案.md#13-提示词初稿)

## 验证记录（2026-12-06）

- 通过：`go test -short ./internal/insights ./internal/infra/availability ./internal/safety/llmgate ./internal/api/admin/insights ./internal/api/system ./cmd/server .`。新增路由测试使用本机临时 HTTP 服务，未调用真实付费模型。
- 通过：前端 `npm run type-check`、`npm run lint`、`npm run build`；生产构建含复盘与群聊入口、十家族 WebP 头像。类型检查曾被并行修改的 `features/channels/components/dashboard/ChannelConcurrency.vue` 阻断，最新复核已通过；本任务未修改该组件。
- 通过：前端新增 4 个测试文件、9 条用例（groupchat Store / 页面、复盘服务 / Store）；覆盖认证切换、旧请求回填、暂停恢复、消息游标与占位更新、上限禁用、筛选分页和旧报告保留。
- 通过：`node scripts/arch-check.mjs`，前端分层与循环依赖、后端架构边界均通过。
- 统一门禁已运行，停在 `frontend/src/features/usage-journal/forest/ForestPanel.vue` 裸 LF，应为 CRLF；单独后端 lint 仅报 `internal/management/forest/store.go:161` 的 `QF1001`。均属并行森林任务，本任务未修改。
- 门禁另提示后端新增文件未暂存；本次未执行暂存、提交或推送。统一门禁未通过，不能视为发布验收完成。
- 真实运行数据库清空、真实模型效果、浏览器完整流程尚未验证；保留上方整体走查项。七份提示词仍为待审阅稿。
