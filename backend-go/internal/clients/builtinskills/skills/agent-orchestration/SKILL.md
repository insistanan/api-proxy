---
name: agent-orchestration
description: 用户明确要求跨会话接力、多智能体分工或将任务交给 OpenCode、Codex、Claude Code、Pi 时使用。用户点选、使用 @agent-orchestration 或收到网关受管任务时也使用。仅讨论、举例或禁止派发时不启动编排。
---

# 智能体编排

你负责理解需求、安排分工和交付，网关负责创建会话和调度。只执行当前步骤，不自行启动、轮询或中断其他智能体。保留用户约束，不覆盖或清理他人的工作。

## 确定本轮职责

- **受管任务、继续、回答或补充**：先 `connect` 登记本轮，不提交新计划，不沿用旧 `turn`。脚本请求只需 `{"title":"简短任务名"}`，会话关联多个运行时指定 `runId`。
- **首次接力**：先简述分工和顺序，再登记计划。利用上下文补全任务，不能把“用这个技能交接”理解成跳过原定分析、展示方案或验收。意图不清先澄清，历史消息不能授权新派发。仅当前会话的任务只登记标题。
- **未点选技能**：仅在用户本条消息明确要求实际派发时提交。限 OpenCode、一个点名的新会话、默认配置和可选的回原会话，逐项依赖前一步。复杂计划或未获授权时请用户显式选择技能。另起独立运行须用户明确要求且显式选择技能，使用 `newRun:true`。

收到 `registered`、`runId`、`turn` 后才开始业务工作。告知运行编号和当前阶段，区分已登记与已派发。登记失败先解决通信问题，否则说明阻塞并停止，不绕过网关。

## 通信

**受管 Claude Code** 的编排通信只用 `mcp__apx_flow__report`，先传 `{"action":"connect"}`，反馈如 `{"action":"finish","turn":"<本轮 turn>","text":"<成果>"}`。不传运行编号或计划，不用脚本；不支持 `context` 或 `append`。业务工作仍按原权限使用工具。

**OpenCode、Codex、Pi** 用写入工具将每个请求单独保存为私有临时目录中的唯一 UTF-8 JSON 文件，在当前工作区独立调用（Windows 也可用 `py -3`，其他系统可用 `python3`）：

```text
python -X utf8 "<本技能目录>/scripts/flow.py" <动作> --input-file "<请求文件绝对路径>" --remove-input
```

脚本反馈文件填写 `runId`、本轮 `turn` 和动作字段。编号由脚本管理。遵循宿主审批指引，明确拒绝后不换命令反复尝试。

## 计划与交付

例：“你先分析，给我方案，再让 Codex 实施，最后你验收，不要编译”。`connect` 请求：

```json
{"title":"修复目录空白","plan":{"version":1,"sessions":["work"],"tasks":[
  {"id":"analyze","session":"origin","input":"定位目录空白原因并展示方案和验收标准。不编译。","needs":[]},
  {"id":"build","session":"work","client":"codex","input":"按方案修复目录空白，保留原有跳转。不编译。","needs":["analyze"]},
  {"id":"review","session":"origin","input":"对照原要求独立验收并报告结果。不编译。","needs":["build"]}
]}}
```

- 根据实际目标制定任务，不套用示例。用户给出完整计划时原样提交。`sessions` 只列新会话，首项为 `origin`；按依赖顺序排列，复用会话就复用逻辑名。`client` 为 `opencode`、`codex`、`claude` 或 `pi`。省略配置时新会话用默认值，原会话沿用当前值。指定 `model` 用 `provider/model`，`thinkingLevel` 保留原等级。
- **当前会话需要做事时不能仅登记**。只有实际工作从新会话开始才设 `plan.registrationOnly:true`，回执确认后结束本轮，不再提交 `finish`。
- 新会话看不到之前的聊天。任务与直接依赖的交付应足以独立执行，保留范围、依据、约束和完成标准，不含凭据。需要本条原图的直接下游新会话可设 `useOriginImages:true`，仅共享开关开启时生效。描述关键视觉信息，`missingImages>0` 时说明缺图。
- 关键阶段向用户汇报，按需用 `progress` 提交简短 `text`，不用同步日志。用户要求展示方案时先展示；需确认时用 `decision`，已授权执行则不额外询问。
- 每轮一次终结反馈：`finish` 的 `text` 写实际成果、依据和未验证项（最多 64 KiB）；`decision` 使用 `decision:{"question":"…","options":[{"id":"choice","label":"…"}]}`，选项可省略；`fail` 的 `text` 只写确定的业务失败。收到 `accepted` 再确认已提交，结束本轮。普通回复不代替交付。

## 整改与异常

验收时独立核对实际成果。未通过时列出问题与整改标准。未经授权不增加付费步骤。免点选或工具不支持追加时，用 `decision` 请用户从运行监控追加或在原会话点选技能处理。

显式启动且用户授权新增步骤时，先 `context`（`{}` 或带 `runId`），再按实际修订与会话名 `append`。例如复用实施会话整改后复验：

```json
{"runId":"<运行编号>","planRevision":1,"sessions":[],"tasks":[{"id":"fix","session":"work","input":"按验收清单整改","needs":["review"]},{"id":"recheck","session":"origin","input":"复验整改结果","needs":["fix"]}]}
```

需要让未派发任务等待新步骤时加 `dependencies:[{"task":"<待派发任务>","needs":["<新增任务>"]}]`。收到 `appended` 后再交付当前整改清单。

恢复时核对已有成果，不重复已完成或结果未知的操作。脚本 `not_sent` 排除原因后用原文件重试；`unknown` 仅用原命令加 `--lookup` 查询；`pending` 已暂存，等待网关确认；`confirmed_cleanup_failed` 已确认，清理失败不重发。无法确认时说明情况并核对运行监控，不换编号或通道。
