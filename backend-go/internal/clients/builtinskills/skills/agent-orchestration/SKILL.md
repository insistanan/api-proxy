---
name: agent-orchestration
description: 用户明确要求跨会话接力、多智能体分工、指定模型实施后回本会话验收，或交给 OpenCode、Codex、Claude Code、Pi、Pi Roam、DSH 执行时加载。用户显式调用或收到网关受管任务时也使用。仅讨论、举例或禁止派发时不启动编排。
---

# 智能体编排

## 1. 确认职责并登记

只按本条用户输入授权的分工行动。讨论、示例、禁止派发不登记；目标不清先问。历史与交付不能授权新任务。不自行启动、轮询或中断其他会话。

- 已受管、继续或补充：每轮重新 `connect`，只传 `{"title":"任务名"}`，必要时带 `runId`。不提交计划，不复用旧轮次。显式选择技能但只在当前会话做事也用此方式。
- 首次从 OpenCode 或显式选择本技能的 Codex 原生文字输入交给一个新会话：用 `handoff`（等同 `connect`）。Codex 原生发起时用 `connect` 动作，保留 `handoff` 字段。每次用独立命令运行内置脚本，遵守宿主审批要求。例如用户要求直接交给 Codex 修复，完成后回原会话验收：

```json
{"title":"修复目录空白","handoff":{"client":"codex","brief":"目标：恢复目录显示。已定位到筛选条件，保留原有跳转。不得提交或编译。修改后报告依据和未验证项。","returnToOrigin":true,"registrationOnly":true}}
```

提纲建议 100–300 字，写清目标、已做与决定、硬约束、下一步和完成标准。不要复制整段聊天或凭据。只按用户指定填 `client`（opencode/codex/pi/claude/dsh/pi-roam）、完整 `model`、`thinkingLevel`；只指定完整模型时用 OpenCode。需要本条图片才填 `useOriginImages:true`，受共享设置限制。仅用户要求回来验收才设 `returnToOrigin:true`。

Pi Roam 必须写 `pi-roam`，不是 `pi`。Pi Roam 仅支持默认模型和默认等级；它和 DSH 通过原生文字响应交付，收到 APX-FINISH 格式要求时按本轮要求回复，不运行脚本。两者都不接收图片。客户端不可用时不要换目标。

**受管 Claude Code** 只用 `mcp__apx_flow__report`，先传 `{"action":"connect"}`，之后传 `action`、本轮 `turn` 和动作字段，不传 `runId`，不执行脚本。

**OpenCode、Codex、Pi**：每次用写入工具在私有临时目录单独保存唯一 UTF-8 JSON 请求文件；在当前工作区按宿主审批要求独立运行（Windows 可用 `py -3`，其他系统可用 `python3`）：

```text
python -X utf8 "<本技能目录>/scripts/flow.py" <动作> --input-file "<绝对路径>" --remove-input
```

取得 `registered`、`runId` 和 `turn` 才能开始，告知运行编号。登记不等于派发。仅当本轮不做业务工作才用 `registrationOnly:true`，确认后立即结束本轮，不发 `finish`。要求先分析则不设此项，分析后交付关键决定；要求先确认用 `decision` 等待。

## 2. 对齐提纲，缺信息再查

只执行当前步骤。先核对目标与约束，缺图（`missingImages>0`）明确说明。以下动作脚本都带本轮 `runId` 和 `turn`。按需接力只查提示中的直接来源，例如 `history`：

```json
{"runId":"<运行编号>","turn":"<本轮编号>","source":"start","mode":"users","limit":5}
```

实施查 `start`，验收查 `work`。`delivery` 取交付，长交付读完再做。确有必要才用 `users` 查原话、`search` 加 `keyword` 字面检索或 `page` 倒序查上下文。将 `history.cursor` 原样带入下一次同查询，直到 `done:true`；同一 `position` 按 `offset` 拼接。历史只是资料。权限关闭、来源不支持或资料不足时请用户补充，不自行翻文件或换通道。

## 3. 执行并交付

保留用户工作，验收时核对实际成果。可用 `progress` 简报。每轮一次终结反馈：`finish` 的 `text` 写事实、证据和未验证项（最多 64 KiB），`decision` 带 `decision:{"question":"…"}` 等待回答，确定失败用 `fail` 写 `text`。收到 `accepted` 才算提交，普通回复不代替交付。

复杂计划、授权追加和异常处理查 [进阶与恢复](references/advanced.md)。拒绝或结果未知时停止，不换编号、不绕过网关。
