package opencodev2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"insistanan/api-proxy/internal/management/agentflow"
)

// 白名单投影，不把原生消息、工具载荷或元数据交给调用者。
type visibleMessage struct {
	marker
	SessionID string        `json:"sessionID"`
	Text      string        `json:"text"`
	Synthetic bool          `json:"synthetic"`
	Ignored   bool          `json:"ignored"`
	Summary   bool          `json:"summary"`
	Parts     []visiblePart `json:"parts"`
	Content   []visiblePart `json:"content"`
}

type visiblePart struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	Synthetic bool   `json:"synthetic"`
	Ignored   bool   `json:"ignored"`
}

var sensitiveText = regexp.MustCompile(`(?i)(?:\b(?:authorization|cookie|proxy_access_key|proxy_login_key|api[_-]?key|password|access[_-]?token|refresh[_-]?token|secret|token)["']?\s*[:=]|\bbearer\s+\S+|\bsk-[a-z0-9_-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)

func (m visibleMessage) visible() string {
	if m.Type != "user" && m.Type != "assistant" || m.Synthetic || m.Ignored || m.Summary || m.Metadata.Instruction != nil || strings.HasPrefix(m.ID, "msg_apxf_") {
		return ""
	}
	text := m.Text
	if m.Parts != nil || m.Content != nil {
		var parts []string
		for _, part := range append(m.Parts, m.Content...) {
			if part.Type == "text" && !part.Synthetic && !part.Ignored {
				parts = append(parts, part.Text)
			}
		}
		text = strings.Join(parts, "\n")
	}
	if sensitiveText.MatchString(text) {
		return "[已隐藏含敏感字段的消息]"
	}
	return text
}

var (
	errAmbiguous   = fmt.Errorf("%w: 原生历史边界或顺序不明确", agentflow.ErrConflict)
	errUnavailable = fmt.Errorf("%w: 原生历史不可用，请核对会话和工作区", agentflow.ErrConflict)
	errBudget      = fmt.Errorf("%w: 原生历史超出读取范围，请用户补充必要资料", agentflow.ErrInvalid)
	errCompacted   = fmt.Errorf("%w: 原生历史已压缩，无法确认完整内容", agentflow.ErrConflict)
)

// ReadHistory 每次按原生逆序重新命中上界，再计算相对位置；不接受外部原生游标。
func (d *Driver) ReadHistory(ctx context.Context, b agentflow.HistoryBoundary, visit func(string, string) bool) error {
	if !messageID.MatchString(b.MessageID) || b.EndIdle != "" && !messageID.MatchString(b.EndIdle) {
		return errAmbiguous
	}
	before, err := d.session(ctx, b.SessionID, b.Workspace)
	if err != nil {
		return historyFailure(ctx)
	}
	if err := d.walkHistory(ctx, b, visit); err != nil {
		return err
	}
	after, err := d.session(ctx, b.SessionID, b.Workspace)
	if err != nil || after.ProjectID != before.ProjectID || after.Time.Created != before.Time.Created {
		return historyFailure(ctx)
	}
	return nil
}

func historyFailure(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errUnavailable
}

// 原生列表有时只含消息标记。详情也使用同一读取预算、受信连接和会话内标识。
func (d *Driver) historyData(ctx context.Context, path string, remaining *int64, out any) error {
	if *remaining <= 0 {
		return errBudget
	}
	var raw []byte
	if err := d.request(ctx, http.MethodGet, path, nil, &raw, *remaining); err != nil {
		if err == errResponseSize {
			return errBudget
		}
		return historyFailure(ctx)
	}
	*remaining -= int64(len(raw))
	if !utf8.Valid(raw) || json.Unmarshal(raw, out) != nil {
		return errUnavailable
	}
	return nil
}

func (d *Driver) visibleText(ctx context.Context, session string, m visibleMessage, remaining *int64) (string, error) {
	if m.Type != "user" && m.Type != "assistant" || m.Synthetic || m.Ignored || m.Metadata.Instruction != nil || strings.HasPrefix(m.ID, "msg_apxf_") {
		return "", nil
	}
	if m.Text != "" || m.Parts != nil || m.Content != nil {
		return m.visible(), nil
	}
	var response struct {
		Data visibleMessage `json:"data"`
	}
	if err := d.historyData(ctx, "/api/session/"+session+"/message/"+m.ID, remaining, &response); err != nil {
		return "", err
	}
	item := response.Data
	if item.ID != m.ID || item.Type != m.Type || item.SessionID != "" && item.SessionID != session {
		return "", errAmbiguous
	}
	if item.Summary {
		return "", errCompacted
	}
	return item.visible(), nil
}

func (d *Driver) walkHistory(ctx context.Context, b agentflow.HistoryBoundary, visit func(string, string) bool) error {
	query := url.Values{"order": {"desc"}, "limit": {"16"}}
	seen := make(map[string]bool)
	remaining := int64(16 << 20)
	inWork, found, full, compacted := false, false, false, false
	for range 128 {
		path := "/api/session/" + b.SessionID + "/message?" + query.Encode()
		var page struct {
			Data   []visibleMessage `json:"data"`
			Cursor *struct {
				Next string `json:"next"`
			} `json:"cursor"`
		}
		if err := d.historyData(ctx, path, &remaining, &page); err != nil {
			return err
		}
		if page.Data == nil || len(page.Data) > 16 || page.Cursor == nil {
			return errUnavailable
		}
		for _, m := range page.Data {
			if !messageID.MatchString(m.ID) || m.Type == "" || seen[m.ID] || m.SessionID != "" && m.SessionID != b.SessionID {
				return errAmbiguous
			}
			seen[m.ID] = true
		}
		for _, m := range page.Data {
			if err := ctx.Err(); err != nil {
				return err
			}
			if m.Type == "location-switched" {
				return errAmbiguous
			}
			if m.Type == "compaction" || m.Summary {
				if found || inWork {
					return errCompacted
				}
				compacted = true
			}
			if m.ID == b.EndIdle {
				if m.Type != "idle" || m.Outcome != "succeeded" || found {
					return errAmbiguous
				}
				inWork = true
				continue
			}
			if m.ID == b.MessageID {
				if m.Type != "user" || b.EndIdle != "" && !inWork {
					return errAmbiguous
				}
				found = true
				inWork = false
			} else if inWork && (m.Type == "idle" || m.Type == "user" || m.Type == "shell" || m.Type == "synthetic" && !m.loadedInstruction()) {
				return errAmbiguous
			}
			if !found && !inWork {
				continue
			}
			if !full {
				text, err := d.visibleText(ctx, b.SessionID, m, &remaining)
				if err != nil {
					return err
				}
				if text != "" {
					full = !visit(m.Type, text)
				}
			}
			// 实施侧即使一页已满，也须继续核实结束标记确属目标输入。只开放交付轮次。
			if found && (full || b.EndIdle != "") {
				return nil
			}
		}
		if page.Cursor.Next == "" {
			if found {
				return nil
			}
			if compacted {
				return errCompacted
			}
			return fmt.Errorf("%w: 未找到原生历史截止消息", agentflow.ErrConflict)
		}
		if len(page.Data) == 0 || len(page.Cursor.Next) > 4096 || query.Get("cursor") == page.Cursor.Next {
			return errAmbiguous
		}
		query.Del("order")
		query.Set("cursor", page.Cursor.Next)
	}
	return errBudget
}
