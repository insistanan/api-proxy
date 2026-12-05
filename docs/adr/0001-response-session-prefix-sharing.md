# Responses 会话历史前缀共享

同一对话的独立轮次（无 `previous_response_id`）每次提交都保存完整历史，导致磁盘与缓存随轮次线性增长：实测单个对话 110 个会话合计 49 MB，而全部唯一条目只有约 1.77 MB，重复倍数约 63。决定改为**前缀共享**：新会话只保存与某条已有会话不同的后缀，父前缀不复制；读取时沿父链拼回完整历史。

## 决策

- `response_sessions` 增加 `parent_id`、`prefix_count`、`head_hash`、`history_hash`。
- 子会话在 `response_session_items` 中的 `seq` 从 `prefix_count` 开始，只存后缀；`message_count` 仍是完整历史条数。
- 父会话写入的 `[0, prefix_count)` 前缀必须不可变：只允许追加（`seq >= 当前条数`）和整份重写前先“物化”子会话。
- 父候选按 `head_hash`（首条目的内容哈希）在同一 `conversation_id` 内取最近创建者，再用 `history_hash`（逐条串联哈希）判断候选历史是否为新历史的完整前缀；哈希缺失或覆盖关系不成立时退回逐条比较，取公共前缀长度作为 `prefix_count`。实测该策略与“全对话最优父”字节数完全一致：49 MB → 1.86 MB。
- 旧数据不批量改写：升级时只补列并回填 format=1 既有行的 `head_hash/history_hash/message_count`，既有会话继续作为根；新会话逐步共享前缀。旧 `history_format=0` 行不参与（等待 3D 清理）。
- `history_hash` 只优化写路径比较；损坏、缺失或回退到更早边界时置空，读取仍以父链拼接为准，不影响正确性。

## 写路径

`commit` 分两种：

1. **增量追加**（同一会话、版本匹配、非 replace、`write.base > 0`）：保持原 `parent_id/prefix_count/head_hash`，只在 `write.base` 之后写新条目。父前缀未被触碰。完整追加时用 `history_hash` 串联新条目；回退到更早边界时删除 `write.base` 之后的旧行，并先物化共享前缀越过该边界的子会话。
2. **重写/新会话**（replace、分支新行、`write.base == 0`）：
   - `replace`（compaction）一律回到根：`parent_id=''`、`prefix_count=0`，整份重写；重写前先物化仍引用本会话的子会话。
   - 分支：候选父为版本冲突的原会话，校验公共前缀后共享。
   - 独立新会话：候选父为同对话中 `head_hash` 相同、最近创建的会话。
   - 校验不通过（公共前缀为 0）则作为根保存。

## 读路径

`load` 递归解析父链：取 `父.Messages[:prefix_count]` 再拼接本会话自有行。深度上限与 `visited` 集合防止损坏数据造成死循环；父缺失、`prefix_count` 超出父长度、序号不连续都显式报错，不返回半份历史。

## 清理与删除

- `deleteSessionIDs`（自动清理、容量淘汰、对话删除共用）在删除前先物化“父在删除集合内、子不在集合内”的子会话：把父的 `[0, prefix_count)` 条目复制进子表并清零 `parent_id`，然后删除父。整段对话删除时父子同在集合内，无需物化。
- `replace` 同理，只物化直接子会话；更深层子会话的前缀内容不因本次重写改变，无需处理。
- 父前缀行不可单独删除：任何 `DELETE FROM response_session_items` 都按 `session_id` 定位，父子行不相交。

## 迁移与回滚

- 升级：`initSchema` 检测缺列后 `ensureColumn` 补四列，建 `(conversation_id, head_hash)` 索引；首次补出 `parent_id` 时回填 format=1 会话的 `head_hash/history_hash/message_count`（逐条读取一次，不重写正文）。
- 回退：旧二进制读子会话会因 `seq` 不从 0 开始而报“序号不连续”，不会静默丢历史。**回退必须使用升级前备份**；仓库不提供自动降级。
- 可选（需用户确认）：一次性把既有 49 MB 会话按前缀重写为共享存储，约回收 47 MB；属批量改写，未获确认前不做。

## 验证

- 单元测试：独立轮次形成父子链、重启后拼回完整历史、父被清理/compaction/删除时子会话自动物化、损坏父链显式报错。
- 验收：同一对话 20 分钟内新增轮次后，会话条目总字节数相对单个最大会话不超过约 2–3 倍（数据本身每轮有新增条目，理论下限是唯一条目总量）。
