# TODO

方案见 [方案](方案.md)。每完成一项打钩。

## P1

- [x] 1. 后端：新增 `utils.TruncateRunes`，替换按字节截断，合并 `truncateGateSnippet` / `truncateAuditText`
- [x] 2. 后端：`codec/json.go` map 遍历按 key 排序（`sortedKeys`）
- [x] 3. 后端：新增 `codec.MustMarshal`，替换 6 处忽略错误的 `json.Marshal`
- [x] 4. 前端：`http.ts` 新增 `proxyStreamRequest`
  - [x] 4.1 实现 `proxyStreamRequest`（认证代次检查、401 处理、复用 `responseErrorMessage`）
  - [x] 4.2 `translation.ts` 改用 `proxyStreamRequest`
  - [x] 4.3 `channel-test.ts` 改用 `proxyStreamRequest`
  - [x] 4.4 类型检查和单测

## P2

- [x] 5. 后端：`multi_channel_failover.go` 合并亲和判断，提取 `releaseAttempt`
- [x] 6. 后端：重构 `formatJSONWithCompactArrays`
  - [x] 6.1 类型白名单收成 set
  - [x] 6.2 去冗余判断、合并重复拼接
  - [x] 6.3 `compact` 改表驱动
- [x] 7. 后端零散重构
  - [x] 7.1 `token_counter.go` 拆出 `estimateMapItemTokens`
  - [x] 7.2 `metrics_query.go` 提取累加函数
  - [x] 7.3 `plugins/dsh.go` 拆出 `parseDSHIndexEntry`，删多余 ID 计算
  - [x] 7.4 `contains` / `containsString` 换成 `slices.Contains`
- [x] 8. 前端：`datetime.ts` 新增 `formatDateTimeOr`、`formatRelativeTime`，删局部日期函数，解决 `formatDateTime` 重名
- [x] 9. 前端：新建 `shared/utils/format.ts`，统一字节/数字/compact 数字/时长/token 格式化（`formatBytes`、`formatMib`、`formatCompactNumber`、`formatDuration`、`formatTokenCount`），替换各页面局部实现

## P3

- [x] 10. 后端：拆分 `RunProxyRequest`（抽出 `rejectPreRequestHook`、`routeCompactionRequest`、`maskObservedPrompts`、`bindConversationLease`，主函数 123 行）
  - [x] 10.1 `handleSingleChannelProxy` 参数收进结构体
  - [x] 10.2 `handleNormalResponse` 提取 `patchClaudeUsage`，用 `gjson` 取 model
  - [x] 10.3 `normalizeRole` 一组补注释
- [x] 11. 前端
  - [x] 11.1 `readTranslation` 按协议分派
  - [x] 11.2 拆分 `McpView` 开关处理函数
- [x] 12. 其余超过 160 行的函数逐个拆分
  - [x] 12.1 后端 6 处：`snapshotSessionRows`、`ProcessChunk`、`buildRequest`、`readStream`、`retryCompatibility`、`requestImageDescriptions`（新增基准 `gemini_stream_bench_test.go`、`responses_bench_test.go`，分配数与基线一致）
  - [x] 12.2 前端超长函数逐个拆分（测试 describe 回调不拆）：核对原清单 11 处中 8 处已 <=160 行，拆分剩余 `useChannelModal`、`useChannelQuickMode`、`channel.ts` store 及 ESLint 全量检出的 `useDisguiseSettings`、`useExtensionsSettings`、`notifications.ts` store（全部收敛至 <=160 行）
- [x] 13. protocol 三包（codec、converters、tokenusage）及全仓库 `errcheck` 全量清理：清零全部 `errcheck` 问题（`golangci-lint run --new=false --enable-only=errcheck` 为 0 issues）

## 遗留跟进

- [x] 补测试：`patchClaudeUsage`（缺失、虚假值、缓存 token、压缩），基准：gjson 取 model 约 0.33ms/1 alloc，对比 Unmarshal 约 4.96ms/4447 allocs（约 450KB 请求体）

- [x] 补测试：多字节截断边界（`internal/infra/utils/truncate_test.go`）
- [x] 补测试：map 输出顺序稳定（`internal/protocol/codec/json_test.go`）
- [x] 补测试：`MustMarshal`（`internal/protocol/codec/json_test.go`）
- [x] 补测试：`proxyStreamRequest`（401 清理、认证代次变更、错误解析，`frontend/src/shared/services/http.test.ts`）
- [x] 补测试：`formatDateTimeOr`、`formatRelativeTime`（`frontend/src/shared/utils/datetime.test.ts`）

## 门禁与验证流程调整

- [x] 14. 源码跟踪校验本地降级为警告、后续步骤继续执行；CI 和 `--full` 仍报错
- [x] 15. 长度规则统一：golangci funlen 改为 160 行并启用；前端 ESLint 加 `max-lines-per-function: 160`，`*.test.ts` 关闭
- [x] 16. 六项目录/文档登记校验合并为一个步骤，一次遍历、一份报告
- [x] 17. errcheck 明确方向：随第 13 项清完后全量开启（`scripts/check.mjs` 以 `--new=false --enable-only=errcheck,funlen` 全量强拦，测试文件按规范豁免）
- [x] 18. `docs/规范与不变量.md` 性能条款：仅热路径要求基准；以分配数为主要判据；基线在改动前工作区跑，不维护 HEAD 副本；`-count` 取 6
