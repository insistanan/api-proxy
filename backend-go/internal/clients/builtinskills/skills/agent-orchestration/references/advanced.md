# 进阶与恢复

## 复杂计划

复杂分工需用户点选技能或输入以 `@agent-orchestration` 开头。自动加载不等于点选。用户明确要求另起独立运行才使用 `newRun:true`。完整计划按用户原样交给 `connect`；`plan` 与 `handoff` 互斥。示例：

```json
{"title":"设计与复核","plan":{"version":1,"sessions":["build","check"],"tasks":[
  {"id":"design","session":"origin","input":"分析并展示方案，不提交。"},
  {"id":"implement","session":"build","client":"codex","input":"按方案实施，不提交。","needs":["design"]},
  {"id":"verify","session":"check","client":"opencode","input":"独立核对实现，不改文件。","needs":["implement"]}
]}}
```

`sessions` 只列新会话，首项固定当前 `origin`，后续每项按依赖顺序排列；复用会话就复用逻辑名。新会话省略配置用默认值，原会话沿用当前配置。明确指定时照录 `model` 与 `thinkingLevel`。仅登记可用 `plan.registrationOnly:true`。直接下游需要本条图片才设 `useOriginImages:true`。显式计划不提供按需历史，任务和直接交付必须自足。

## 追加

验收未通过时列明整改标准，未经授权不新增付费步骤。受管 Claude 不支持追加。按需接力的追加由用户在运行监控处理或在原生输入显式选技能；不要从受管提示自行追加。

授权后先 `context`（`{}` 或带 `runId`），再用本次修订和实际会话名 `append`：

```json
{"runId":"<运行编号>","planRevision":1,"sessions":[],"tasks":[{"id":"fix","session":"build","input":"按验收清单整改","needs":["verify"]},{"id":"recheck","session":"check","input":"复验整改结果","needs":["fix"]}]}
```

让未派发任务等待新步骤可加 `dependencies:[{"task":"<待派发任务>","needs":["<新增任务>"]}]`。收到 `appended` 后再交付清单。

## 恢复

脚本 `not_sent` 排除原因后重试原文件；`unknown` 只用原命令加 `--lookup` 查询；`pending` 是反馈已暂存，等待网关确认；`confirmed_cleanup_failed` 已确认，清理失败不重发。`history` 只读，不暂存、不查询回执。无法确认就核对运行监控，不换编号或通道。自动接力关闭时告知设置入口，不降档或绕过授权。恢复后先核对已有成果，不重复结果未知的操作。
