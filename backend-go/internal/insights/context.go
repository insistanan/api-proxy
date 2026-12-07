package insights

import (
	"fmt"
	"unicode/utf8"
)

// ContextEvent 保留执行证据及其来源，避免把工具输出、环境规则归责于用户。
// 图片与思考正文不进入分析。长文本保留头尾并明确标记省略。
type ContextEvent struct {
	Role      string `json:"role"`
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	Name      string `json:"name,omitempty"`
	CallID    string `json:"callId,omitempty"`
	Model     string `json:"model,omitempty"`
	Error     bool   `json:"error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func limitContext(text string, limit int) (string, bool) {
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	runes := []rune(text)
	keep := (limit - 80) / 2
	return string(runes[:keep]) + fmt.Sprintf("\n[中间省略 %d 字]\n", len(runes)-keep*2) + string(runes[len(runes)-keep:]), true
}

func appendContext(turn *Turn, event ContextEvent) {
	// 单轮执行过程可能远大于完整会话的其他轮次；限制正文预算及事件数量，
	// 保留开头与最新的执行结果，省略数量单独发送，不能暗示模型已看过全文。
	event.Text, event.Truncated = limitContext(event.Text, 6000)
	turn.Context = append(turn.Context, event)
	cost := 0
	for _, entry := range turn.Context {
		cost += utf8.RuneCountInString(entry.Text) + 160
	}
	for (cost > 18000 || len(turn.Context) > 80) && len(turn.Context) > 2 {
		cost -= utf8.RuneCountInString(turn.Context[1].Text) + 160
		turn.Context = append(turn.Context[:1], turn.Context[2:]...)
		turn.OmittedEvents++
	}
}
