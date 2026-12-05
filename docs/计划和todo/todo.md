# TODO

每完成一项就把 `[ ]` 改成 `[x]`。背景、依据和风险见 [方案.md](方案.md)。

## 基线记录（改动前先做）

- [x] 记录 `GET /api/diagnostics/memory?gc=1` 的 GC 后存活量、堆空闲未归还
  - 2026-12-05：`heap_live_after_gc` 84.3 MiB，`heap_idle` 69.2 MiB，`heap_inuse` 101.3 MiB，`sys` 189.7 MiB，`next_gc` 161.4 MiB；`responses_cache` 110 个会话 56.2 MiB（预算 64 MiB）
- [x] 记录任务管理器工作集（当前基线 111.8 MB）
  - 2026-12-05 实测进程工作集 227.7 MiB（238,759,936 字节），早期文档基线 111.8 MB 是另一时段读数
- [x] 记录 `conversations.db`、`logs.db` 文件大小与 `PRAGMA freelist_count`
  - `conversations.db` 1,064,591,360 字节（约 0.99 GiB），freelist 5 页
  - `logs.db` 1,493,815,296 字节（约 1.39 GiB），freelist 65,976 页（约 258 MiB），`auto_vacuum=0`
  - `traffic_bodies` 4,492 行约 961 MiB；`client_request` 1,731 行约 552 MiB，`upstream_request` 1,643 行约 515 MiB
- [x] 记录 `app_logs` 总行数与 `gate/pending`、`forest` 行数
  - `app_logs` 168,611 行；`gate/pending` 109,300 行；`forest` 31,331 行
- [x] 记录单个对话的会话重复倍数（当前基线 63 倍）
  - `conv_77338ce89f73ff67`：110 个 session 合计 49,084,957 字节，最大单个 779,733 字节，重复倍数 62.9

## 阶段 0：配置与环境变量（不改代码）

- [ ] 0.1 设置 `GOMEMLIMIT=96MiB`（必要时加 `GOGC=50`），做有无对照实验并记录工作集
- [ ] 0.2 将设置项 `historyCacheMB` 从 64 调到 32，观察续轮延迟和 SQLite 重载
- [ ] 0.3 设置 `logBudgetMB`（512 或 1024）并确认 `logRetentionDays`，观察 `logs.db` 增长是否收敛

## 阶段 1：小改动

- [x] 1.1 `middleware/logger.go` 的 `defaultSkipPrefixes` 加入 `/api/security/gate/pending`、`/api/forest/`，补测试，确认 `Auth-Success` 同步静默
  - 已加前缀；`Auth-Success` 改为复用 `isDefaultSilentRequest`，两处名单不再分叉；`logger_test.go` 覆盖前缀、OPTIONS、健康检查与写操作不被静默
- [x] 1.1 决定 `/api/conversations` 列表接口是否加入静默名单
  - 加入：只静默列表入口本身（`defaultSkipPaths` 精确匹配，兼容尾部斜杠），`/api/conversations/:id` 等详情与写操作仍记录，保留审计能力
- [x] 1.2 `config_loader.go` 摘要未变时不输出“配置已重载”，补测试
  - `applyConfigDataLocked` 返回 `published`，`reloadFromDisk` 只在其为 true 时打印；`config_reload_log_test.go` 覆盖无变化/真实变化与返回值语义
- [x] 1.3 `stream.go:720` 的 `upstream stream failed` 错误体截断，并检查同类位置，补测试
  - 新增 `utils.TruncateErrorPayload`（2048 字符，保留首部，按 rune 截断）与 `utils.ErrorPayloadLimit`
  - 覆盖位置：`api/responses/stream.go`、`api/chat/stream.go`、`api/gemini/stream.go`、`togemini/{stream,responses}.go`、`management/modelfingerprint/stream.go`；`providers.UpstreamStreamFailedError.Error()` 与 `proxycore` 的响应处理失败日志同样截断（`Payload` 保留完整正文供分类）
  - 测试：`internal/infra/utils/truncate_error_test.go`、`internal/protocol/providers/responses_messages_stream_test.go`；相关包测试全通过
- [x] 1.4 前端 `GatePendingNotification.vue` 的 `POLL_IDLE_MS` 调大到 5000–10000，保持隐藏标签页暂停
  - 改为 5000ms；4s 请求超时仍有余量，有待确认项时保持 `POLL_ACTIVE_MS=500`；`document.hidden` 暂停逻辑未动，ESLint 通过
- [ ] 1.5 阶段 1 验收：重启后 `app_logs` 中轮询行不再增长，`配置已重载` 只在真实变化时出现

## 阶段 2：日志存储瘦身

- [x] 2.0 读 `storage/logger`、`storage/logbody` 现有设计，确定 2.1、2.2 的具体做法
  - 现状：≥4 KiB 正文按 sha256 内容寻址进 `traffic_bodies`，`traffic_body_refs` 持有引用；读取由 `body_storage.go` 的 `trafficSelect()` 在 SQL 里 `CASE` 还原，`QueryTrafficLogs` / `QueryTrafficByRequestID` / 前端上下文比较三处各自 `Scan`。
  - 结论：2.1 只对 `upstream_request` 建差分（同请求的 `client_request` 是它的超集，实测 1643 对里 1502 对前 4 KiB 完全相同，公共前缀中位 292 KB、后缀约 39 KB）；2.2 用标准库 gzip，只压 ≥16 KiB 的正文。两者都落在写事务内完成，读取侧统一收口到 `scanTrafficRow`。
- [x] 2.1 `client_request` 与 `upstream_request` 合并存储，读取接口仍返回还原后的独立正文
  - `traffic_bodies` 增加 `base_hash` / `prefix_runes` / `suffix_runes`；差分行只存中间段，内容地址用 `traffic-body-delta-v1:` 域前缀哈希，避免与完整正文哈希互相覆盖
  - 只在共享部分 ≥4 KiB 且超过正文一半时建差分；基准正文被差分行引用时，自动清理与 `Purge` 都不删（`NOT EXISTS ... d.base_hash = ...`）
  - 旧库启动时 `migrateBodyStorage` 补列；只读打开时按 `pragma_table_info` 探测，缺少差分层列就退回旧语义，不强制迁移
  - 测试：`body_delta_test.go`（差分往返、缺基准显式报错、旧库只读、清理/Purge 保留基准）
- [x] 2.2 抽样评估 gzip 压缩比，再决定是否对 `traffic_bodies.body` 压缩，并兼容旧数据
  - 抽样 200 条：gzip(6) 压缩比 3.16、gzip(1) 2.79、zlib(6) 3.16；全库 4,492 行 `traffic_bodies` 约 1,092 MiB 原文
  - 按该样本推算：只 gzip 时正文约 399 MiB；差分 + gzip 约 242 MiB（相对原文 1,237 MiB 约 5.1 倍）
  - 实现：`traffic_bodies.encoding` 记录 `''`/`gzip`，压缩无收益时保留原文；旧行编码为空即原文，`decodeStoredBody` 兼容；解压上限 8 MiB，超限显式报错
- [ ] 2.3 评估 `logs.db` 空闲页回收方案（`VACUUM` 或 `incremental_vacuum`），执行前备份并取得确认
  - 代码已完成，线上库未动：新建日志库用 `auto_vacuum=INCREMENTAL`，删除只把空闲页留在尾部，清理循环每轮 `reclaimFreePages(1024)` 分批截断；旧库不改模式（切换模式必须整体 `VACUUM`，不能在启动时隐式执行），`compactLocked` 对旧库仍走整体 `VACUUM`
  - `Store.autoVacuum` 记录实际模式；测试：`vacuum_test.go`（新库增量、已有库保持 0、`Purge` 后文件缩回、非增量库不回收）
  - 待确认：现有 `logs.db`（1.39 GiB，freelist 65,976 页）要回收需先备份、手动整体 `VACUUM` 一次并把 `auto_vacuum` 切到增量
- [ ] 2.4 决定 `logBudgetMB` 默认值是否改为有限值；若改，同步 README 与 README-en 并写配置迁移
  - 现状：默认 0（不限），`ValidateGatewaySettings` 只接受 0 或 64–1048576 MiB；改成有限值属用户可见行为变更，等决策
- [x] 2.5 修正“缓存命中率”公式并统一各端口径（计划外新增，由真实日志统计表暴露）
  - 原公式 `cacheRead / (cacheRead + input)` 把 `input` 当成未缓存余量，但多数中转（deepseek、quick-opus55 等）的 `input_tokens` 已是含缓存的**总输入**，导致命中率被压到约 50%
  - 只读核对：`quick-opus55` 上游 `message_start` 报 `input=115883`，`message_delta` 报 `input=18747 + cache_read=93693 + cache_creation=3443`，三者相加正好等于 115883；`deepseek-flash` 同为总量式；`claude-sonnet`、`gemini`、`deepseek-v4.1` 则 `input` 只报未缓存余量
  - 统一口径：`tokenusage.TotalInputTokens` 在 `cacheRead > input` 时按“未缓存余量 + 读 + 写”求和，否则按总量式取 `max(input, read+creation)`；`CacheHitRate` 与前端 `shared/utils/tokens.ts` 用同一判据，命中率不超过 100%
  - 后端：`metrics_query.go`、`metrics_history.go`、`request_stats.go` 改为**逐条归一后再汇总**（同一窗口常混两种口径，先求和再套公式会算错）；`request_stats.go` 的 SQL 内联同一 CASE 表达式；`cachekeepalive` 命中率/覆盖率改走 `tokenusage`
  - 前端：新增 `shared/utils/tokens.ts`（+ `tokens.test.ts`）；`channelMetricsFormat`、`KeyTrendChart`、`StatsTrendChart`、`RequestLogsView`、`usage-journal` 票据全部改用同一函数
  - 跨桶聚合也逐条归一：`RequestStatsPoint` 新增 `cacheHitRate`（后端 SQL 内联 `normalizedInputSQL` 求和后再除）、`KeyHistoryDataPoint` 新增 `totalInputTokens` 供前端加权；`StatsTrendChart` 改用后端 `point.cacheHitRate`，`KeyTrendChart` 改用 `totalInputTokens ?? 单点归一`，避免同桶两种口径混算
  - 交叉验证：用同一 CASE 表达式对只读基线库求值 = Go/Python 口径 74.21%，三者一致；按小时分桶抽样也一致（最新桶 94.24%）；`go test` 涉及包全绿（新增 `request_stats_test.go` 覆盖混合口径），前端 19 个测试文件 178 项通过，`vue-tsc`、ESLint、`scripts/check.mjs` 通过
  - 顺带发现（已另立 2.6 修复）：用量账本 `usage_buckets` 的日总量把 `input+output+creation+cache_read` 直接相加，总量式上游因此虚高 1.66–1.96 倍，影响热力图、票据总额与森林成长
- [x] 2.6 修正用量账本与森林成长的 Token 总量口径（计划外新增，承接 2.5 的顺带发现）
  - 问题：`usage_facts` / `usage_buckets` 的总量按四项直接相加。总量式上游的 `input` 已含缓存读取，再加 `cache_read`/`creation` 就是重复计数；基线库合计虚高 1.23 倍，单模型最高 1.96 倍
  - 关键约束：同一小时内、同一模型都可能混用两种口径（基线库 109 个桶里 70 个混合），只能**逐条归一后再聚合**；对已聚合分桶套 CASE 会有 0.53% 偏差
  - 后端：`usage_facts` / `usage_buckets` 新增 `input_total`，写入时用 `tokenusage.TotalInputTokens` 归一；`usage_buckets` 总量与 `credits`、活跃时间、峰值小时、模型榜全部改为 `input_total + output`
  - 迁移：`ledger_state.revision` 记录版本；旧库打开时（`migrate.go`）补列并一次性回填——事实逐条归一，分桶从事实逐条重建（缺失键按事实补建），重建 `usage_activity` 部分索引；事实已清理的孤儿分桶用聚合值兜底；迁移幂等，二次打开不重复累加
  - 前端：`JournalUsage` 新增 `inputTotal`，票据“输入合计”“未缓存输入”与缓存命中率都改用归一值（`presentation.ts` + `presentation.test.ts`）
  - 顺带修复同类问题：缓存保活累计 Token 原按 `input+read+creation+output` 相加，`CacheKeepaliveStatus` 新增 `inputTotalTokens`，展示改为 `inputTotalTokens + output`
  - 只读验证（备份副本 `ledger-copy.db`，用 `sqlite3` backup API 生成，不触碰线上库）：事实回填后 0 行口径错误、分桶合计与事实合计完全相等（653,460,947），无孤儿分桶；2026-12-05 日总量 214,226,608 → 154,091,510（1.39 倍）
  - 测试：`migrate_test.go`（混合口径日总量与日历一致、旧库回填与新口径、二次打开幂等、孤儿分桶兜底、`Credits`/活跃时间走归一）；`go build ./...`、`go test ./internal/storage/usageledger` / `internal/management/forest` / `internal/orchestration/cachekeepalive` / `internal/protocol/tokenusage` 全绿，`gofmt` 干净；前端 31 个测试文件 269 项通过，`vue-tsc`、ESLint 无输出
  - 线上库未动：需部署新二进制，首次启动自动完成迁移（2 分钟内超时）

## 阶段 3：会话历史去重

- [x] 3.0 读 `docs/规范与不变量.md`、`docs/架构说明.md` 的会话与持久化章节
  - 约束：历史按请求起始版本提交，`Commit` 后容器所有权移交缓存；`previous_response_id` 恢复前缀；独立根另存；`prune`/`deleteWith` 不得删掉仍被引用的父前缀；`historyCacheMB` 实时控制缓存预算；旧 `messages_json` 首次提交转存条目表、之后置空
- [x] 3.1 验证旧 independent session 是否被 `previous_response_id` 回头引用，决定方案走向
  - 只读基线：`traffic_logs` 中 402 条可解析的 Responses `client_request`（另 22 条正文被截断）全部没有 `previous_response_id`；全文出现的 2015 次都来自 system prompt 正文，不是 JSON 字段
  - `response_session_mappings` 815 条，每个 session 恰好 1 个 response ID，被多映射的 session 为 0，说明旧独立会话从未被续轮引用
  - 结论：可先做 3A（独立会话提交后不进内存缓存）；磁盘重复仍在，49 MB 条目只对应 393 个唯一 `item_json`（约 1.7 MB），3C 值得继续评估
- [x] 3.2 3A：independent session 提交后不进内存缓存，或每个 `conversation_id` 只缓存最新一个，补测试
  - 实现：`Turn` 记录 `independent`，`commitSnapshot` 在 `independent` 时一律 `removeCachedSessionLocked`（历史仍落 SQLite）；续轮按预算缓存
  - 测试：`independent_cache_test.go`（独立轮次不占缓存预算但可冷加载、续轮仍缓存、淘汰后可从磁盘恢复）；`go test ./...` 全绿
- [x] 3.3 写 3C 前缀共享的设计说明（含 `prune`、`deleteWith` 的引用处理、数据迁移、回滚），涉及架构决策时记录 ADR
  - 设计：[3c-会话前缀共享设计](3c-会话前缀共享设计.md)；决策：[ADR 0001](../adr/0001-response-session-prefix-sharing.md)
  - 覆盖：父候选与公共前缀、增量/重写写路径、父链读取防环限深、`prune`/容量淘汰/`deleteWith`/`replace`/回退边界前的子会话物化、补列回填、降级须用备份
- [x] 3.4 3C：实现前缀共享存储并迁移，验证重复倍数降到接近 1 倍
  - 实现：`prefix.go` 父链拼接与候选选择；`sqlite_store.go` 补 `parent_id/prefix_count/head_hash/history_hash` 列、索引、首升级回填、删除前物化；`sqlite_commit.go` 增量追加、重写共享、`replace` 回根
  - 测试：`prefix_test.go` 覆盖两/三级父链、重启还原、删除/compaction/回退物化、损坏前缀报错、旧库回填、20 轮增量；`go test ./...` 全绿
  - 复用验证：20 轮模拟对话 `response_session_items` 总行数与总字节恰好等于唯一条目总量（重复倍数 1.0）；按只读基线换算，既有 110 个会话 49,084,957 字节可降到约 1,864,999 字节，命中 107/110
- [ ] 3.5 3D：处理旧格式 `messages_json` 数据（等待 7 天自然清理，或备份后清理并 `VACUUM`），需用户确认
- [ ] 3.6 阶段 3 验收：同一对话 20 分钟内会话总字节数与单个最大会话接近
  - 机制已由单元测试验证（总字节 = 唯一条目总量）；线上验收需部署新二进制后观察真实对话，当前实例仍是旧版本

## 阶段 4：CPU 与 GC

- [ ] 4.1 取得同意后临时接入 pprof，采集 `heap`、`allocs`，验证后移除
- [ ] 4.2 定位约 20 MiB 非历史缓存的存活内存（候选：`cachekeepalive`、`safety/pipeline`、`httpclient`）
- [ ] 4.3 合并流式事件的重复整体解码，用 `gjson` 快速判断类型，保持用量补丁与失败判定行为
- [ ] 4.4 减少非流式路径的多次编解码和 `parseInputToItems` 整份重解
- [ ] 4.5 评估 Messages 本地 token 估算的分配与耗时
- [ ] 4.6 评估 `ResponsesItem` 大字段改存 `json.RawMessage`，需要的话单独立项

## 验收与收尾

- [ ] 重新记录基线表中的全部指标并与改动前对比
- [ ] 跑 `node scripts/check.mjs` 通过门禁（发布前用 `--full`）
- [ ] 若有用户可见变化，更新 `CHANGELOG.md`；改 README 时中英文同步
- [ ] 根据最终结果更新 `docs/架构说明.md`、`docs/开发说明.md` 的内存与存储段落
