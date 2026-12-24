package opencodev2

import (
	"context"
	"net/http"
	"net/url"
	"slices"

	"insistanan/api-proxy/internal/management/agentflow"
)

// 历史定位只解码边界所需字段，正文、工具调用和推理不进入观察结果。
type marker struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Outcome  string `json:"outcome"`
	Metadata struct {
		Instruction *struct {
			Paths []string `json:"paths"`
		} `json:"instruction"`
	} `json:"metadata"`
}

// 原生服务用 instruction.paths 标记执行中自动加载的指令；它不是新的用户输入。
// 其他 synthetic 为中断操作保留介入标记，不靠正文或显示描述猜测来源。
func (m marker) loadedInstruction() bool {
	return m.Type == "synthetic" && m.Metadata.Instruction != nil && len(m.Metadata.Instruction.Paths) > 0
}

type inboxItem struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionID"`
	Type      string `json:"type"`
	Delivery  string `json:"delivery"`
}

func (d *Driver) inbox(ctx context.Context, id string) ([]inboxItem, error) {
	var response struct {
		Data []inboxItem `json:"data"`
	}
	if err := d.request(ctx, http.MethodGet, "/api/session/"+id+"/inbox", nil, &response, 128<<20); err != nil {
		return nil, err
	}
	if response.Data == nil {
		return nil, errSession
	}
	for _, item := range response.Data {
		if item.SessionID != id || item.ID == "" || item.Type == "" {
			return nil, errSession
		}
	}
	return response.Data, nil
}

func (d *Driver) pending(ctx context.Context, id string) (bool, error) {
	for _, kind := range []string{"permission", "form"} {
		var response struct {
			Data []struct{} `json:"data"`
		}
		if err := d.request(ctx, http.MethodGet, "/api/session/"+id+"/"+kind, nil, &response, 4<<20); err != nil {
			return false, err
		}
		if response.Data == nil {
			return false, errSession
		}
		if len(response.Data) != 0 {
			return true, nil
		}
	}
	return false, nil
}

// newestFirst 按服务端顺序扫描。相同毫秒仍按页内位置判断，禁止按消息 ID 或时间重排。
func (d *Driver) newestFirst(ctx context.Context, id string, visit func(marker) (bool, error)) error {
	query := url.Values{"order": {"desc"}, "limit": {"16"}}
	seen := make(map[string]bool)
	for range 128 {
		var page struct {
			Data   []marker `json:"data"`
			Cursor *struct {
				Next string `json:"next"`
			} `json:"cursor"`
		}
		path := "/api/session/" + id + "/message?" + query.Encode()
		if err := d.request(ctx, http.MethodGet, path, nil, &page, 128<<20); err != nil {
			return err
		}
		if page.Data == nil || page.Cursor == nil {
			return errHistory
		}
		for _, item := range page.Data {
			if !messageID.MatchString(item.ID) || item.Type == "" || seen[item.ID] {
				return errHistory
			}
			seen[item.ID] = true
			stop, err := visit(item)
			if err != nil || stop {
				return err
			}
		}
		if page.Cursor.Next == "" {
			return nil
		}
		if len(page.Data) == 0 || len(page.Cursor.Next) > 4096 {
			return errHistory
		}
		query.Del("order")
		query.Set("cursor", page.Cursor.Next)
	}
	return errHistory
}

type boundary struct {
	user, previous, end marker
	changed             bool
	extra               bool
}

// 逆序经过多个 idle 时保留目标输入之后最近的结束记录。人工对话与换模只为中断操作保留标记。
func (b *boundary) accept(m marker, target string) (bool, error) {
	if m.loadedInstruction() {
		return false, nil
	}
	if b.user.ID != "" {
		switch m.Type {
		case "idle":
			b.previous = m
			return true, nil
		case "location-switched":
			return false, errHistory
		}
		return false, nil
	}
	if m.ID == target {
		if m.Type != "user" {
			return false, errHistory
		}
		b.user = m
		return false, nil
	}
	switch m.Type {
	case "idle":
		if !slices.Contains([]string{"succeeded", "failed", "interrupted"}, m.Outcome) {
			return false, errHistory
		}
		if b.end.ID != "" {
			b.extra = true
		}
		b.end = m
	case "location-switched":
		return false, errHistory
	case "user", "synthetic", "shell":
		b.changed, b.extra = true, true
	case "agent-switched":
		b.changed, b.extra = true, true
	case "model-switched":
		b.changed = true
	}
	return false, nil
}

func (d *Driver) locate(ctx context.Context, id, target string) (boundary, error) {
	var b boundary
	if !sessionID.MatchString(id) || !messageID.MatchString(target) {
		return b, errHistory
	}
	err := d.newestFirst(ctx, id, func(m marker) (bool, error) { return b.accept(m, target) })
	if err != nil {
		return b, err
	}
	if b.user.ID == "" {
		return b, errHistory
	}
	return b, nil
}

func (d *Driver) Observe(ctx context.Context, r agentflow.ObserveRequest) (agentflow.ObserveResult, error) {
	var result agentflow.ObserveResult
	if r.Client != d.ID() || !messageID.MatchString(r.MessageID) {
		return result, errSession
	}
	s, err := d.session(ctx, r.SessionID, r.Workspace)
	if err != nil {
		return result, err
	}
	result.Model, result.ThinkingLevel = s.Model.name(), s.Model.level()
	if r.ConfigOnly {
		result.State = agentflow.ObserveConfig
		return result, nil
	}
	queue, err := d.inbox(ctx, s.ID)
	if err != nil {
		return result, err
	}
	for _, item := range queue {
		if item.ID == r.MessageID {
			if r.Delivered || item.Type != "user" || item.Delivery != "queue" {
				return result, errHistory
			}
			result.State = agentflow.ObserveQueued
			return result, nil
		}
	}
	b, err := d.locate(ctx, s.ID, r.MessageID)
	if err != nil {
		return result, errHistory
	}
	result.Delivered = true
	// 对话中的补充输入和换模由用户掌控，不再视为任务被接管。
	// 中断仍在 Interrupt 中单独核对目标，避免误中断其他在途输入。
	if b.end.ID != "" {
		result.State, result.EndIdle, result.EndOutcome = agentflow.ObserveEnded, b.end.ID, b.end.Outcome
		if b.extra || len(queue) > 0 {
			result.Reason = "原生会话有其他输入，请核对后继续"
		}
		return result, nil
	}
	waiting, err := d.pending(ctx, s.ID)
	if err != nil {
		return result, err
	}
	switch {
	case waiting:
		result.State, result.Reason = agentflow.ObservePending, "等待原生客户端处理权限或表单"
	case s.Time.Busy != nil && (s.Time.Idle == nil || *s.Time.Busy > *s.Time.Idle):
		result.State = agentflow.ObserveRunning
	default:
		result.State, result.Reason = agentflow.ObserveUnknown, "尚未找到本轮结束标记"
	}
	return result, nil
}
