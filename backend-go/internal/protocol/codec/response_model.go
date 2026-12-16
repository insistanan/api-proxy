package codec

import (
	"context"
	"strings"
	"sync"
	"unicode"

	"github.com/tidwall/gjson"
)

// ResponseModelObserver 只接收一次尝试的原始上游数据。流式模式转换后，合成的另一种格式不再参与观测。
type ResponseModelObserver struct {
	protocol string
	stream   bool

	// Messages 的 Provider 在独立 goroutine 读取，取消时主请求可能已开始记录日志。
	mu       sync.Mutex
	model    string
	conflict bool
}

type responseModelKey struct{}

// WithResponseModelObserver 将观测范围限定在原始响应的解码阶段。
func WithResponseModelObserver(ctx context.Context, protocol string, stream bool) (context.Context, *ResponseModelObserver) {
	o := &ResponseModelObserver{protocol: protocol, stream: stream}
	return context.WithValue(ctx, responseModelKey{}, o), o
}

// Snapshot 返回选定的声明和同一次响应内是否存在不同声明。
func (o *ResponseModelObserver) Snapshot() (string, bool) {
	if o == nil {
		return "", false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.model, o.conflict
}

// ModelNameForLog 拒绝无效或过长的标识，截断后比较可能掩盖差异。
func ModelNameForLog(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return ""
	}
	return RedactSensitivePlaceholdersForLog(value)
}

// ObserveUpstreamJSON 在解压后、协议转换前读取完整响应，不持有正文字节。
func ObserveUpstreamJSON(ctx context.Context, body []byte) {
	o, _ := ctx.Value(responseModelKey{}).(*ResponseModelObserver)
	if o == nil || o.stream {
		return
	}
	field := "model"
	if o.protocol == "gemini" {
		field = "modelVersion"
	}
	model := gjson.GetBytes(body, field).Str
	if model == "" || !gjson.ValidBytes(body) {
		return
	}
	// 强制非流式或压缩响应解码后仍可能是包含请求模型名的错误信封。
	if gjson.GetBytes(body, "error").Type != gjson.Null || gjson.GetBytes(body, "type").Str == "error" {
		return
	}
	o.record(model, true)
}

func observeUpstreamEvent(ctx context.Context, event SSEEvent) {
	o, _ := ctx.Value(responseModelKey{}).(*ResponseModelObserver)
	if o == nil || !o.stream || event.Name == "error" {
		return
	}
	if !strings.Contains(event.Data, `"model`) && !strings.Contains(event.Data, `\u`) {
		return
	}
	var model string
	switch o.protocol {
	case "claude":
		model = gjson.Get(event.Data, "message.model").Str
	case "openai":
		model = gjson.Get(event.Data, "model").Str
	case "gemini":
		model = gjson.Get(event.Data, "modelVersion").Str
	case "responses":
		model = gjson.Get(event.Data, "response.model").Str
		if model == "" {
			model = gjson.Get(event.Data, "model").Str
		}
	}
	if model == "" {
		return
	}
	// Chat 和 Gemini 经常在每一帧重复相同的声明，只有新值才需要校验整帧。
	if current, _ := o.Snapshot(); current == model || !gjson.Valid(event.Data) {
		return
	}
	typ := gjson.Get(event.Data, "type").Str
	if typ == "" {
		typ = event.Name
	}
	if typ == "error" || gjson.Get(event.Data, "error").Type != gjson.Null {
		return
	}
	if o.protocol == "claude" && typ != "message_start" {
		return
	}
	terminal := false
	if o.protocol == "responses" {
		switch typ {
		case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
			terminal = true
		}
	}
	o.record(model, terminal)
}

func (o *ResponseModelObserver) record(value string, terminal bool) {
	model := ModelNameForLog(value)
	if model == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.model != "" && !strings.EqualFold(o.model, model) {
		o.conflict = true
	}
	if o.model == "" || terminal {
		// SSE 字段可能引用整帧，包括很大的工具结果。
		o.model = strings.Clone(model)
	}
}
