package claudesdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

// SDK MCP 复用 Claude 的控制流。没有外部服务、目录授权或可执行的 shell 参数。
const (
	flowServer       = "apx_flow"
	flowToolName     = "mcp__" + flowServer + "__report"
	flowMCPConfig    = `{"mcpServers":{"` + flowServer + `":{"type":"sdk","name":"` + flowServer + `"}}}`
	flowInstructions = "每轮先用 " + flowToolName + " 调用 connect。编排登记和反馈只走此工具，不执行 flow.py；业务任务按原权限使用工具。"
	flowSchema       = `{
		"type":"object", "additionalProperties":false, "required":["action"],
		"properties":{
			"action":{"type":"string","enum":["connect","history","progress","decision","finish","fail"]},
			"turn":{"type":"string","description":"除 connect 外，填写本轮登记回执的 turn"},
			"source":{"type":"string","description":"history 直接来源 start 或 work"},
   "mode":{"type":"string","enum":["delivery","users","page","search"]},
   "limit":{"type":"integer","minimum":1,"maximum":20},"keyword":{"type":"string"},
   "cursor":{"type":"object","additionalProperties":false,"properties":{"position":{"type":"integer"},"offset":{"type":"integer"}}},
   "text":{"type":"string","description":"进展、完整交付或失败原因，最多 64 KiB"},
			"decision":{"type":"object","required":["question"],"properties":{
				"question":{"type":"string"},"options":{"type":"array","items":{"type":"object","required":["id","label"],
				"properties":{"id":{"type":"string"},"label":{"type":"string"},"reason":{"type":"string"},"recommended":{"type":"boolean"}}}}
			}}
		}
	}`
)

// SubmitFunc 将宿主核验的原生输入交给网关的本机协议处理器。
type SubmitFunc func(context.Context, agentflow.LocalSource, []byte) (agentflow.LocalReceipt, error)

type flowBridge struct {
	scope  string
	submit SubmitFunc
	ctx    context.Context
	cancel context.CancelFunc
}

func newFlowBridge(scope string, submit SubmitFunc) *flowBridge {
	ctx, cancel := context.WithCancel(context.Background())
	return &flowBridge{scope: scope, submit: submit, ctx: ctx, cancel: cancel}
}

type mcpMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Name            string          `json:"name"`
		Arguments       json.RawMessage `json:"arguments"`
	} `json:"params"`
}

func (s *claudeSession) handleMCP(msg mcpMessage, turn *turnRecord) map[string]any {
	response := map[string]any{"jsonrpc": "2.0"}
	if len(msg.ID) == 0 || string(msg.ID) == "null" {
		// SDK 的外层控制请求仍需确认通知；通知不能执行工具。
		response["result"] = struct{}{}
		return response
	}
	response["id"] = msg.ID
	switch msg.Method {
	case "initialize":
		response["result"] = map[string]any{
			"protocolVersion": msg.Params.ProtocolVersion,
			"capabilities":    map[string]any{"tools": struct{}{}},
			"serverInfo":      map[string]string{"name": flowServer, "version": "1.0.0"},
		}
	case "ping":
		response["result"] = struct{}{}
	case "tools/list":
		response["result"] = map[string]any{"tools": []any{map[string]any{
			"name": "report", "description": "本轮先 connect 登记，再按回执 turn 查询 history 或反馈；finish 提交实际成果，decision 等待用户，fail 终止任务。",
			"inputSchema": json.RawMessage(flowSchema),
		}}}
	case "tools/call":
		if msg.Params.Name != "report" {
			response["error"] = map[string]any{"code": -32602, "message": "未知的编排工具"}
			break
		}
		text, err := s.report(turn, msg.Params.Arguments)
		if err != nil {
			text = "编排结果未确认，请核对运行监控，不要重复执行任务"
			if errors.Is(err, agentflow.ErrInvalid) || errors.Is(err, agentflow.ErrConflict) || errors.Is(err, agentflow.ErrNotFound) {
				text = err.Error()
			}
		}
		response["result"] = map[string]any{"isError": err != nil, "content": []map[string]string{{"type": "text", "text": text}}}
	default:
		response["error"] = map[string]any{"code": -32601, "message": "不支持的 MCP 方法"}
	}
	return response
}

func (s *claudeSession) report(turn *turnRecord, raw json.RawMessage) (string, error) {
	var args struct {
		Action   string                     `json:"action"`
		Turn     string                     `json:"turn"`
		Text     string                     `json:"text"`
		Decision *agentflow.DecisionPayload `json:"decision"`
		Source   string                     `json:"source,omitempty"`
		Mode     string                     `json:"mode,omitempty"`
		Keyword  string                     `json:"keyword,omitempty"`
		Limit    *int                       `json:"limit,omitempty"`
		Cursor   *agentflow.HistoryCursor   `json:"cursor,omitempty"`
	}
	if len(raw) > agentflow.MaxLocalRequest || agentflow.DecodeRequest(raw, &args) != nil {
		return "", fmt.Errorf("%w: 编排工具参数无效", agentflow.ErrInvalid)
	}
	s.mu.Lock()
	if turn == nil || s.turns[s.activeMsgID] != turn || s.closed || s.aborted || turn.Ended {
		s.mu.Unlock()
		return "", fmt.Errorf("%w: 没有可反馈的活跃轮次", agentflow.ErrConflict)
	}
	source, reg := s.sourceLocked(s.flow.scope, turn), turn.Registration
	s.mu.Unlock()

	if args.Action != "history" && (args.Source != "" || args.Mode != "" || args.Keyword != "" || args.Limit != nil || args.Cursor != nil) {
		return "", fmt.Errorf("%w: 仅 history 支持读取参数", agentflow.ErrInvalid)
	}
	var body any
	switch args.Action {
	case "history":
		if reg.Status != "registered" || args.Turn != reg.Turn || args.Text != "" || args.Decision != nil {
			return "", fmt.Errorf("%w: 请使用本轮登记回执查询", agentflow.ErrConflict)
		}
		query := map[string]any{"runId": reg.RunID, "turn": reg.Turn, "source": args.Source, "mode": args.Mode, "keyword": args.Keyword}
		if args.Limit != nil {
			query["limit"] = *args.Limit
		}
		if args.Cursor != nil {
			query["cursor"] = args.Cursor
		}
		body = query
	case "connect":
		if args.Turn != "" || args.Text != "" || args.Decision != nil {
			return "", fmt.Errorf("%w: 登记时只需 action=connect", agentflow.ErrInvalid)
		}
		body = map[string]string{"id": messageUUID(source.MessageID), "title": "Claude Code 受管任务"}
	case agentflow.FeedbackProgress, agentflow.FeedbackDecision, agentflow.FeedbackFinish, agentflow.FeedbackFail:
		if reg.Status != "registered" || args.Turn != reg.Turn {
			return "", fmt.Errorf("%w: 请先用 connect 取得本轮 turn", agentflow.ErrConflict)
		}
		// 同一轮次的相同反馈复用事件号，回执丢失时不产生第二条业务事件。
		content, err := json.Marshal(args)
		if err != nil {
			return "", err
		}
		body = map[string]any{"runId": reg.RunID, "turn": reg.Turn, "eventId": fmt.Sprintf("%x", sha256.Sum256(content)),
			"text": args.Text, "decision": args.Decision}
	default:
		return "", fmt.Errorf("%w: 不支持此编排动作", agentflow.ErrInvalid)
	}
	req, err := json.Marshal(map[string]any{"version": agentflow.LocalProtocol, "action": args.Action, "body": body})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(s.flow.ctx, 10*time.Second)
	defer cancel()
	receipt, err := s.flow.submit(ctx, source, req)
	if err != nil {
		return "", err
	}
	if args.Action == "history" && (receipt.Status != "history" || receipt.RunID != reg.RunID || receipt.Turn != reg.Turn || receipt.History == nil || receipt.History.Source != args.Source || receipt.History.Mode != args.Mode) {
		return "", fmt.Errorf("%w: 历史回执不符", agentflow.ErrConflict)
	}
	if args.Action == "connect" {
		s.mu.Lock()
		turn.Registration = receipt
		s.mu.Unlock()
	}
	out, err := json.Marshal(receipt)
	return string(out), err
}
