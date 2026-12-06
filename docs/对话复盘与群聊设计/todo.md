# 对话复盘与群聊：任务清单

依据见 [方案.md](方案.md)，括号里是对应章节。每完成一项打钩；跨阶段的依赖写在任务后面。

## 0. 准备

- [x] 联网查各模型的二创形象，写头像提示词
- [x] 生成 10 个家族头像，转为 1024px webp（质量 85），放入 `frontend/src/features/groupchat/assets/avatars/`
- [ ] 确认方案第 12 节待确认项

## 1. 后端基础

- [ ] 日志补子代理身份：`RequestLifecycle`、`SystemLogSummary` 增加 `AgentID`、`ParentAgentID`，`proxycore/protocol.go` 写入，补测试（5.2）
- [ ] `arch_test.go` 登记 `insights` 为 L3 和独立外围域（3.1）
- [x] 配置段 `insights`：结构体、默认值、校验、ConfigManager 事务读写、`GET/PUT /api/insights/settings`（11）；已通过配置包、设置接口、服务装配与架构短测试
- [ ] 素材库：打开 `.config/insights.db`、建表与补列迁移、`meta` 读写（4.1）
- [ ] 清空素材 / 清空群聊：范围、运行中拒绝、确认串校验（4.2）
- [ ] 协议归一化：messages / responses / chat / gemini 读成统一消息序列（5.4）
- [ ] 主人输入过滤规则表与 `filtered_json` 预览（5.5）
- [ ] 轮次对齐：重合查找、追加、补全回复、截断与重置判定、幂等（5.6）
- [ ] 抽取器 worker：2 分钟周期、游标推进、批事务、`session_models` 统计、标题、子代理排除、压缩请求跳过，登记 `registerWorker`（5.1、5.3、5.7）
- [ ] 会话结束判定（空闲 3 小时）与最后一轮回复补全（5.8）
- [ ] 模型家族识别（8.2）
- [ ] `GET /api/insights/status`

## 2. 内部调用

- [ ] `llmgate.Prompt.ExcludedChannels`，自动模式下排除指定渠道（6.1）
- [ ] `TextCaller` 实现：历史最多成功渠道 → 排除后编排 → 报错，指定模型优先（6.1）
- [ ] 截断检测与 JSON 输出解析（6.1、6.3）
- [ ] 可用率排序移植：`buildAvailabilityRows` 移到 `infra/availability` 并导出，新增 `RankRows`，`api/channels` 改为调用（6.5）
- [ ] `ImageCaller` 实现：进程内 `ServeHTTP` 调 `/v1/images/generations`，b64 / url 两种返回，格式识别（6.4，依赖待确认项 2）
- [ ] `cmd/server/insights.go` 装配与停机登记

## 3. 对话复盘后端

- [ ] 提示词文件：复盘单批、复盘汇总、提问画像（13.1–13.3）
- [ ] **里程碑：提示词交给你审阅**
- [ ] 复盘任务队列：串行、稳定任务 ID、取消、进度、失败不重试、启动时 interrupted（7.2）
- [ ] 分批与 `context_note` 传递、多批汇总（7.2）
- [ ] 报告保存与重新复盘失败保留旧报告（7.1、7.4）
- [ ] 自动复盘触发：会话结束、≥5 条主人输入、只触发一次（7.3）
- [ ] 提问画像：7 份首次生成、每 5 份重写、立即生成（7.5）
- [ ] 复盘相关接口：sessions、report、reviews、profile、materials/clear（11）

## 4. 群聊后端

- [ ] 提示词文件：摘要、人设、群规、发言、头像提示词（13.4–13.8）
- [ ] **里程碑：提示词交给你审阅**
- [ ] 摘要任务：触发条件、增量分批、quote 校验、失败记 `jobs`（9.1、9.2）
- [ ] 总开关打开时补做最近 7 天摘要（最多 20 个）（8.1）
- [ ] 成员维护：归属、代表模型、显示名与昵称（8.2、8.3）
- [ ] 人设任务：3 份首次生成、每 5 份重写、2000 字上限、锁定（9.3）
- [ ] 入群系统消息与欢迎轮（8.4、10.3）
- [ ] 发言调度：ticker、间隔抖动、活跃期、每日上限、无新素材不发言、手动触发 409（10.1）
- [ ] 一轮的组成：选人权重、接话概率、气泡 `visible_at`（10.2）
- [ ] 发言调用与掉线消息（10.4、10.5）
- [ ] 群聊配图：20 / 80 阈值、占位消息替换、计入上限（10.6）
- [ ] 生成头像（8.3）
- [ ] 群聊相关接口：messages、members、media、rounds、jobs、clear（11）

## 5. 对话复盘前端

- [ ] `types/insights.ts` 与 `features/observability/services/insights-review.ts`
- [ ] `RequestLogsView.vue` 加「对话复盘」标签与 `?tab=review&session=` 同步（14.1）
- [ ] 会话列表：搜索、筛选、游标分页
- [ ] 报告视图：整体评价、亮点、问题卡片、复制优化写法、跳转轮次
- [ ] 主人输入视图与「显示被过滤内容」开关
- [ ] 任务进度轮询与取消
- [ ] 提问画像卡片
- [ ] 设置弹层：自动复盘确认、复盘模型、清空素材两步确认
- [ ] `SystemLogsPanel.vue` 加「复盘此会话」按钮

## 6. 群聊前端

- [ ] 新模块骨架：`features/groupchat`、`eslint.config.js` 的 `featureModules`、`frontend/AGENTS.md` 目录表
- [ ] 路由 `/groupchat`、导航项「主人不在家」、`iconMap` 注册图标（14.2）
- [ ] 消息区：气泡、系统消息、图片预览、画图占位、自动滚动与新消息提示、加载更早消息
- [ ] 轮询 10 秒、页面隐藏暂停、认证代次取消
- [ ] 底部禁用输入与「让大家聊几句」
- [ ] 成员栏与资料卡（昵称、人设编辑、锁定、生成头像）
- [ ] 头像映射与首字母占位
- [ ] 设置抽屉：开关确认、间隔、上限、今日用量、失败任务重试、清空群聊
- [ ] 空状态

## 7. 收尾

- [ ] `getContentType` 补 `.webp`，验证 `/assets/*.webp` 返回 `image/webp`（14.3）
- [ ] 后端测试补齐（15）
- [ ] 前端测试补齐（15）
- [ ] 更新 `backend-go/AGENTS.md`（`insights` 模块、`api/admin/insights`）、`frontend/AGENTS.md`、`docs/架构说明.md`
- [ ] `node scripts/check.mjs` 通过
- [ ] 本地运行整体走查：抽取、手动复盘、自动复盘、启用群聊、成员入群、定时与手动发言、配图、清空
