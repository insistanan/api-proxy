// 请求处理：渠道解析、提示词提取、签名清理、发送与网络追踪。

package proxycore

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

// IsQuickTestRequest 检查请求是否来自快捷测试（通过请求头或 metadata.purpose 判断）。
func IsQuickTestRequest(c *ProxyContext, bodyBytes []byte) bool {
	if c != nil {
		if purpose := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Proxy-Purpose"))); purpose == "quick_test" {
			return true
		}
		if purpose := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Purpose"))); purpose == "quick_test" {
			return true
		}
	}
	if len(bodyBytes) == 0 {
		return false
	}

	metadata, err := extractRequestMetadata(bodyBytes)
	if err != nil {
		return false
	}

	var purpose string
	if len(metadata.Purpose) == 0 || json.Unmarshal(metadata.Purpose, &purpose) != nil {
		return false
	}
	return strings.ToLower(strings.TrimSpace(purpose)) == "quick_test"
}

// requestMetadata 只保存路由所需的字段；RawMessage 保留原始数字精度和字段类型。
type requestMetadata struct {
	Purpose      json.RawMessage
	ChannelIndex json.RawMessage
}

var (
	metadataKeyNeedle     = []byte(`"metadata"`)
	metadataUnicodeNeedle = []byte(`\u`)
)

func extractRequestMetadata(bodyBytes []byte) (requestMetadata, error) {
	if len(bodyBytes) == 0 {
		return requestMetadata{}, nil
	}
	// 无 "metadata" 字面量且无 \u 转义时，无论 JSON 合法与否均无 metadata 字段。
	if !bytes.Contains(bodyBytes, metadataKeyNeedle) && !bytes.Contains(bodyBytes, metadataUnicodeNeedle) {
		return requestMetadata{}, nil
	}
	if !gjson.ValidBytes(bodyBytes) {
		return requestMetadata{}, nil // 非法 JSON 由协议解析阶段报错。
	}
	trimmed := bytes.TrimLeft(bodyBytes, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return requestMetadata{}, nil
	}
	// 单次顶层扫描保留重复根字段"最后值生效"语义，无需整包反序列化。
	var (
		metaVal gjson.Result
		hasMeta bool
	)
	gjson.ParseBytes(bodyBytes).ForEach(func(key, val gjson.Result) bool {
		if key.Str == "metadata" {
			metaVal = val
			hasMeta = true
		}
		return true
	})
	if !hasMeta || metaVal.Type == gjson.Null {
		return requestMetadata{}, nil
	}
	if !metaVal.IsObject() {
		return requestMetadata{}, fmt.Errorf("metadata 必须是对象")
	}
	var result requestMetadata
	metaVal.ForEach(func(key, val gjson.Result) bool {
		switch key.Str {
		case "purpose":
			result.Purpose = json.RawMessage(val.Raw)
		case "channel_index":
			result.ChannelIndex = json.RawMessage(val.Raw)
		}
		return true
	})
	return result, nil
}

// AreAllKeysSuspended 检查渠道的所有 Key 是否都处于熔断状态
// 用于判断是否需要启用强制探测模式
func AreAllKeysSuspended(metricsManager *metrics.MetricsManager, baseURL string, apiKeys []string, channelIndex int) bool {
	if len(apiKeys) == 0 {
		return false
	}

	for _, apiKey := range apiKeys {
		if !metricsManager.ShouldSuspendKey(baseURL, apiKey, channelIndex) {
			return false
		}
	}
	return true
}

// ExtractRequestedChannelIndex 从请求体 metadata.channel_index 中提取显式指定的渠道索引。
// 仅当字段显式存在时才返回 ok=true；若字段类型非法则返回错误，避免静默回退到默认调度。
func ExtractRequestedChannelIndex(bodyBytes []byte) (int, bool, error) {
	if len(bodyBytes) == 0 {
		return 0, false, nil
	}

	metadata, err := extractRequestMetadata(bodyBytes)
	if err != nil {
		return 0, false, err
	}
	rawChannelIndex := bytes.TrimSpace(metadata.ChannelIndex)
	if len(rawChannelIndex) == 0 || bytes.Equal(rawChannelIndex, []byte("null")) {
		return 0, false, nil
	}

	channelIndex, err := strconv.ParseInt(string(rawChannelIndex), 10, 64)
	if err != nil {
		return 0, true, fmt.Errorf("metadata.channel_index 必须是整数")
	}
	if channelIndex < 0 {
		return 0, true, fmt.Errorf("metadata.channel_index 不能小于 0")
	}

	return int(channelIndex), true, nil
}

// ResolveRequestedUpstream 解析显式指定的渠道。
// 这里允许演练/调试显式命中非默认渠道，但会拒绝 deleted 渠道和未配置 BaseURL 的渠道。
func ResolveRequestedUpstream(
	cfgManager *config.ConfigManager,
	kind scheduler.ChannelKind,
	channelIndex int,
	expectedID ...string,
) (*config.UpstreamConfig, int, error) {
	upstream, total, err := cfgManager.GetChannelAtIndexWithCount(string(kind), channelIndex)
	if err != nil {
		return nil, -1, err
	}

	if total == 0 {
		return nil, -1, fmt.Errorf("当前未配置任何 %s 渠道", kind)
	}
	if channelIndex < 0 || channelIndex >= total {
		return nil, -1, fmt.Errorf("metadata.channel_index [%d] 超出 %s 渠道范围", channelIndex, kind)
	}
	if upstream == nil {
		return nil, -1, fmt.Errorf("无法解析 %s 渠道 [%d]", kind, channelIndex)
	}
	if len(expectedID) > 0 && expectedID[0] != "" && upstream.ID != expectedID[0] {
		return nil, -1, fmt.Errorf("渠道配置已变化，指定索引不再对应原渠道，请重新测试")
	}
	if upstream.Status == config.ChannelStatusDeleted {
		return nil, -1, fmt.Errorf("%s 渠道 [%d] 已删除", kind, channelIndex)
	}
	if kind != scheduler.ChannelKindImages && kind != scheduler.ChannelKindEmbeddings && kind != scheduler.ChannelKindDecisions && upstream.ExcludeFromConversation {
		return nil, -1, fmt.Errorf("%s 渠道 [%d] 已设置为不参与对话", kind, channelIndex)
	}
	if strings.TrimSpace(upstream.GetEffectiveBaseURL()) == "" {
		return nil, -1, fmt.Errorf("%s 渠道 [%d] 未配置 BaseURL", kind, channelIndex)
	}

	return upstream, channelIndex, nil
}

func ExtractPromptsFromClaude(messages []types.ClaudeMessage) []string {
	prompts := make([]string, 0, 3)
	for _, msg := range messages {
		if strings.EqualFold(msg.Role, "user") {
			appendPromptsFromContent(&prompts, msg.Content, 3)
		}
	}
	return prompts
}

// ExtractPromptsFromOpenAI 只读取原生 Chat 中的用户消息，不为提示词再解码一份历史。
func ExtractPromptsFromOpenAI(messages []any) []string {
	prompts := make([]string, 0, 3)
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		role, _ := msg["role"].(string)
		if strings.EqualFold(role, "user") {
			appendPromptsFromContent(&prompts, msg["content"], 3)
			if len(prompts) == 3 {
				break
			}
		}
	}
	return prompts
}

// AppendResponsesItemPrompts 按入口解码顺序收集用户提示词。工具输出也会解码到 Content，需先检查类型。
func AppendResponsesItemPrompts(prompts []string, item types.ResponsesItem) []string {
	if len(prompts) >= 3 || item.Role != "" && !strings.EqualFold(item.Role, "user") {
		return prompts
	}
	switch item.Type {
	case "message", "text", "input_text":
		appendPromptsFromContent(&prompts, item.Content, 3)
	}
	return prompts
}

func ExtractPromptsFromGemini(contents []types.GeminiContent) []string {
	prompts := make([]string, 0, 3)
	for _, content := range contents {
		if content.Role != "" && !strings.EqualFold(content.Role, "user") {
			continue
		}
		for _, part := range content.Parts {
			appendPrompt(&prompts, part.Text, 3)
		}
	}
	return prompts
}

// extractLatestUserPrompt 用于单次调用摘要，跳过工具结果并从最近的用户文本开始查找。
// 会话标题仍使用原来的首条提示词；这里接收安全管线处理后的 JSON 正文。
func extractLatestUserPrompt(apiKind string, body []byte) (string, error) {
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(body) {
		var root map[string]interface{}
		if err := json.Unmarshal(body, &root); err != nil {
			return "", fmt.Errorf("解析调用摘要的请求正文失败: %w", err)
		}
		return "", nil
	}
	var itemsVal gjson.Result
	switch apiKind {
	case "messages", "chat":
		itemsVal = gjson.GetBytes(body, "messages")
	case "responses":
		itemsVal = gjson.GetBytes(body, "input")
		if itemsVal.Type == gjson.String {
			if strings.TrimSpace(itemsVal.Str) != "" {
				if p := normalizePrompt(itemsVal.Str); p != "" {
					return p, nil
				}
			}
			return "", nil
		}
	case "gemini":
		itemsVal = gjson.GetBytes(body, "contents")
	default:
		return "", nil
	}
	if !itemsVal.IsArray() {
		return "", nil
	}
	items := itemsVal.Array()
	contentField := "content"
	if apiKind == "gemini" {
		contentField = "parts"
	}
	for index := len(items) - 1; index >= 0; index-- {
		item := items[index]
		if !item.IsObject() {
			continue
		}
		var role, itemType string
		if r := item.Get("role"); r.Type == gjson.String {
			role = r.Str
		}
		if t := item.Get("type"); t.Type == gjson.String {
			itemType = t.Str
		}
		implicitUser := role == "" && (apiKind == "gemini" || (apiKind == "responses" && (itemType == "" || itemType == "message")))
		if !strings.EqualFold(role, "user") && !implicitUser {
			continue
		}
		content := item.Get(contentField)
		if content.Type == gjson.String {
			if p := normalizePrompt(content.Str); p != "" {
				return p, nil
			}
			continue
		}
		if content.IsArray() {
			var found string
			content.ForEach(func(_, part gjson.Result) bool {
				if !part.IsObject() {
					return true
				}
				if apiKind == "gemini" {
					if th := part.Get("thought"); th.Type == gjson.True {
						return true
					}
				} else {
					bt := part.Get("type")
					if bt.Type != gjson.String || (bt.Str != "text" && bt.Str != "input_text") {
						return true
					}
				}
				if txt := part.Get("text"); txt.Type == gjson.String {
					if p := normalizePrompt(txt.Str); p != "" {
						found = p
						return false
					}
				}
				return true
			})
			if found != "" {
				return found, nil
			}
		}
	}
	return "", nil
}

// NormalizePromptTexts 把已提取的纯文本提示词按会话观测口径清洗、去重，至多保留 3 条。
func NormalizePromptTexts(texts ...string) []string {
	prompts := make([]string, 0, len(texts))
	for _, text := range texts {
		appendPrompt(&prompts, text, 3)
	}
	return prompts
}

func ExtractPromptJSONFieldPrompts(bodyBytes []byte, field string) []string {
	var payload map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return nil
	}
	prompts := make([]string, 0, 3)
	appendPromptsFromContent(&prompts, payload[field], 3)
	return prompts
}

func appendPromptsFromContent(prompts *[]string, content interface{}, limit int) {
	if len(*prompts) >= limit {
		return
	}
	switch value := content.(type) {
	case string:
		appendPrompt(prompts, value, limit)
	case []types.ClaudeContent:
		for _, block := range visionmedia.NormalizeContentBlocks(value) {
			if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
				appendPrompt(prompts, text, limit)
			}
		}
	case []types.ContentBlock:
		for _, block := range visionmedia.NormalizeContentBlocks(value) {
			if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
				appendPrompt(prompts, text, limit)
			}
		}
	case []interface{}:
		for _, item := range value {
			appendPromptsFromContent(prompts, item, limit)
			if len(*prompts) >= limit {
				return
			}
		}
	case map[string]interface{}:
		if text, ok := visionmedia.ExtractTextFromBlock(value); ok {
			appendPrompt(prompts, text, limit)
		}
		for _, key := range []string{"content", "text", "input_text"} {
			appendPromptsFromContent(prompts, value[key], limit)
			if len(*prompts) >= limit {
				return
			}
		}
	}
}

func appendPrompt(prompts *[]string, prompt string, limit int) {
	prompt = normalizePrompt(prompt)
	if prompt == "" || len(*prompts) >= limit {
		return
	}
	for _, current := range *prompts {
		if current == prompt {
			return
		}
	}
	*prompts = append(*prompts, prompt)
}

func normalizePrompt(prompt string) string {
	prompt = cleanAndExtractRealPrompt(prompt)
	return strings.TrimSpace(strings.ReplaceAll(prompt, "\r\n", "\n"))
}

func cleanAndExtractRealPrompt(prompt string) string {
	return conversation.NormalizeUserPrompt(prompt)
}

var (
	signatureKeyNeedle  = []byte(`"signature"`)
	signatureEscNeedle  = []byte(`\u0073`)
	signatureNullNeedle = []byte("null")
)

// mayContainEmptySignature 快速预检请求体中是否可能存在空或 null 的 signature 字段。
// 正常带非空思考签名的多轮对话直接跳过整包解码与重序列化；遇到 Unicode 转义键时保守放行。
func mayContainEmptySignature(body []byte) bool {
	if bytes.Contains(body, signatureEscNeedle) {
		return true
	}
	offset := 0
	for offset < len(body) {
		idx := bytes.Index(body[offset:], signatureKeyNeedle)
		if idx < 0 {
			return false
		}
		pos := offset + idx + len(signatureKeyNeedle)
		offset = pos
		for pos < len(body) && isJSONSpace(body[pos]) {
			pos++
		}
		if pos >= len(body) || body[pos] != ':' {
			continue
		}
		pos++
		for pos < len(body) && isJSONSpace(body[pos]) {
			pos++
		}
		if pos+1 < len(body) && body[pos] == '"' && body[pos+1] == '"' {
			return true
		}
		if pos+4 <= len(body) && bytes.Equal(body[pos:pos+4], signatureNullNeedle) {
			return true
		}
	}
	return false
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// RemoveEmptySignatures 移除请求体中 messages[*].content[*].signature 的空值
// 用于预防 Claude API 返回 400 错误
// 仅处理已知路径：messages 数组中各消息的 content 数组中的 signature 字段
// enableLog: 是否输出日志（由 envCfg.Current().EnableRequestLogs 控制）
// apiType: 接口类型（Messages/Responses/Gemini），用于日志标签前缀
func RemoveEmptySignatures(bodyBytes []byte, enableLog bool, apiType string) ([]byte, bool) {
	if len(bodyBytes) == 0 || !mayContainEmptySignature(bodyBytes) {
		return bodyBytes, false
	}
	decoder := json.NewDecoder(bytes.NewReader(bodyBytes))
	decoder.UseNumber() // 保留数字精度

	var data map[string]interface{}
	if err := decoder.Decode(&data); err != nil {
		return bodyBytes, false
	}

	modified, removedCount := removeEmptySignaturesInMessages(data)
	if !modified {
		return bodyBytes, false
	}

	if enableLog && removedCount > 0 {
		log.Printf("[%s-Preprocess] 已移除 %d 个空 signature 字段", apiType, removedCount)
	}

	// 使用 Encoder 并禁用 HTML 转义，保持原始格式
	newBytes, err := codec.MarshalJSONNoEscape(data)
	if err != nil {
		return bodyBytes, false
	}
	return newBytes, true
}

// removeEmptySignaturesInMessages 仅处理 messages[*].content[*].signature 路径
// 返回 (是否有修改, 移除的字段数)
func removeEmptySignaturesInMessages(data map[string]interface{}) (bool, int) {
	modified := false
	removedCount := 0

	messages, ok := data["messages"].([]interface{})
	if !ok {
		return false, 0
	}

	for _, msg := range messages {
		msgMap, ok := msg.(map[string]interface{})
		if !ok {
			continue
		}

		content, ok := msgMap["content"].([]interface{})
		if !ok {
			continue
		}

		for _, block := range content {
			blockMap, ok := block.(map[string]interface{})
			if !ok {
				continue
			}

			if sig, exists := blockMap["signature"]; exists {
				if sig == nil {
					delete(blockMap, "signature")
					modified = true
					removedCount++
				} else if str, isStr := sig.(string); isStr && str == "" {
					delete(blockMap, "signature")
					modified = true
					removedCount++
				}
			}
		}
	}

	return modified, removedCount
}

// RequestValidationError 表示请求在发送前无法满足目标协议契约。
// 这类错误应返回客户端，不能通过换 Key 重试，也不能污染渠道健康。
type RequestValidationError struct {
	Err error
}

func (err *RequestValidationError) Error() string { return err.Err.Error() }

func (err *RequestValidationError) Unwrap() error { return err.Err }

// httptrace 的回调可能晚于请求返回，复用连接也可能和后台拨号同时发生。
type networkTrace struct {
	mu                             sync.Mutex
	phase                          string
	reused                         bool
	idle                           time.Duration
	family                         string
	headerLimit                    time.Duration
	dns, tcp, tls, upload, headers networkSpan
}

type networkSpan struct {
	start time.Time
	total time.Duration
	count int
}

func (s *networkSpan) begin(now time.Time) {
	s.start = now
	s.count++
}

func (s *networkSpan) finish(now time.Time) {
	if !s.start.IsZero() {
		s.total += now.Sub(s.start)
		s.start = time.Time{}
	}
}

func (s networkSpan) elapsed(now time.Time) string {
	if s.count == 0 {
		return "-"
	}
	if !s.start.IsZero() {
		return (s.total + now.Sub(s.start)).Round(time.Microsecond).String() + "（未完成）"
	}
	return s.total.Round(time.Microsecond).String()
}

func (t *networkTrace) attach(req *http.Request) *http.Request {
	trace := &httptrace.ClientTrace{
		GetConn: func(string) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.phase = "获取连接"
			t.upload, t.headers = networkSpan{}, networkSpan{}
			t.reused = false
			t.idle = 0
		},
		DNSStart:          func(httptrace.DNSStartInfo) { t.begin("DNS", &t.dns) },
		DNSDone:           func(info httptrace.DNSDoneInfo) { t.end(&t.dns, info.Err) },
		ConnectStart:      func(network, _ string) { t.begin(network, &t.tcp) },
		ConnectDone:       func(_, _ string, err error) { t.end(&t.tcp, err) },
		TLSHandshakeStart: func() { t.begin("TLS", &t.tls) },
		TLSHandshakeDone:  func(_ tls.ConnectionState, err error) { t.end(&t.tls, err) },
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.reused = info.Reused
			t.idle = info.IdleTime
			// 连接池可能先于并行拨号返回连接，不能把后台建连时间算到上传阶段。
			now := time.Now()
			t.dns.finish(now)
			t.tcp.finish(now)
			t.tls.finish(now)
			t.phase = "上传请求"
			t.upload.begin(now)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			now := time.Now()
			t.upload.finish(now)
			if info.Err == nil {
				t.phase = "等待响应头"
				t.headers.begin(now)
			}
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (t *networkTrace) begin(phase string, span *networkSpan) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.upload.count != 0 {
		return
	}
	t.phase = phase
	if span == &t.tcp {
		t.family = phase
	}
	span.begin(time.Now())
}

func (t *networkTrace) end(span *networkSpan, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.upload.count == 0 {
		span.finish(time.Now())
		if err == nil {
			t.phase = "等待连接就绪"
		}
	}
}

func (t *networkTrace) record(req *http.Request, resp *http.Response, apiType string, proxy bool) {
	t.mu.Lock()
	now := time.Now()
	phase, reused, idle, family := t.phase, t.reused, t.idle, t.family
	dns, tcp, handshake, upload, headers := t.dns, t.tcp, t.tls, t.upload, t.headers
	t.mu.Unlock()
	if phase == "" {
		return // 准入或配置阶段结束，尚未进入网络传输。
	}
	mode := "直连"
	if proxy {
		mode = "代理"
	}
	protocol := "-"
	if resp != nil {
		phase, protocol = "收到响应头", resp.Proto
		headers.finish(now)
	}
	if family == "" {
		family = "-"
	}
	limit := ""
	if t.headerLimit > 0 {
		limit = " 响应头时限=" + t.headerLimit.String()
	}
	log.Printf("[%s-Network] attemptId=%s 出站=%s 阶段=%s 协议=%s 复用=%t 空闲=%s DNS=%s 拨号次数=%d 最后拨号=%s TCP=%s TLS=%s 上传=%s 等待响应头=%s%s",
		apiType, logger.AttemptIDFromContext(req.Context()), mode, phase, protocol, reused, idle.Round(time.Millisecond),
		dns.elapsed(now), tcp.count, family, tcp.elapsed(now), handshake.elapsed(now), upload.elapsed(now), headers.elapsed(now), limit)
}

// 非流式 Transport 和 Client 的期限都可能先到。只认本轮成功写完且尚未取得最终响应头的超时。
func (t *networkTrace) timedOutWaitingForHeaders(stream bool, err error) bool {
	if stream {
		return httpclient.IsWaitHeaderTimeout(err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.headers.start.IsZero() && errors.Is(err, context.DeadlineExceeded)
}

func extendedHeaderTimeout(req *http.Request, service string, settings *config.EnvConfig) time.Duration {
	if settings.HighReasoningHeaderTimeout <= settings.ResponseHeaderTimeout {
		return 0
	}
	// 只借用本次发送的最终正文，不依赖日志采集，也不打开 GetBody 副本。
	body, ok := upstreamreq.BufferedBytes(req)
	if !ok || !converters.HasHighReasoningEffort(service, body) {
		return 0
	}
	return time.Duration(settings.HighReasoningHeaderTimeout) * time.Second
}

var errExtendedHeaderTimeout = errors.New("请求已写完，等待上游响应头超时，未自动重发")
var errRequestLog = errors.New("准备上游请求日志失败")

// 发送前读取日志正文也可能返回 EOF，不能据此判定上游地址故障。
func localSendFailureKind(err error) string {
	switch {
	case errors.Is(err, errRequestLog):
		return "request_log"
	case errors.Is(err, httpclient.ErrClientSetup):
		return "configuration_error"
	default:
		return ""
	}
}

// SendRequest 将请求交给 internal/infra/httpclient.Send 发送，并记录业务日志和请求流量。
// 流式请求使用不设整体超时的客户端，通过 context 处理取消，通过 body reader 检查空闲超时。
// apiType 用于标记入口协议的日志；共享准入则使用请求上下文中绑定的实际上游协议。
// 请求超时由入口指定，零表示沿用全局请求超时。渠道许可由选渠方持有。
func SendRequest(req *http.Request, upstream *config.UpstreamConfig, envCfg *config.EnvConfig, isStream bool, apiType string, proxyURL string, requestTimeoutOverride time.Duration, conversation bool) (*http.Response, error) {
	if hasStreamOverride(req, upstream) {
		isStream = upstream.ResolveStreamMode(isStream)
	}
	httpclient.PrepareInferenceHeaders(req, isStream)
	if err := req.Context().Err(); err != nil {
		closeRequestBody(apiType, req)
		return nil, err
	}
	if logger.AttemptIDFromContext(req.Context()) == "" {
		req = req.WithContext(logger.ContextWithAttemptID(req.Context(), logger.NewRequestID()))
	}
	policy := capturePolicy(req.Context(), envCfg)
	req = req.WithContext(logger.ContextWithCapturePolicy(req.Context(), policy))
	if req.URL.Scheme == "https" && upstream.InsecureSkipVerify && policy.Request {
		log.Printf("[%s-Request-TLS] 警告: 正在跳过对 %s 的TLS证书验证", apiType, upstreamreq.RedactURL(req.URL.String()))
	}

	settings := envCfg.Current()
	headerTimeout := time.Duration(settings.ResponseHeaderTimeout) * time.Second
	var extended time.Duration
	if conversation {
		extended = extendedHeaderTimeout(req, upstream.ServiceType, settings)
	}
	log.Printf("[%s-Request] requestId=%s attemptId=%s %s %s", apiType, logger.RequestIDFromContext(req.Context()), logger.AttemptIDFromContext(req.Context()), req.Method, upstreamreq.RedactURL(req.URL.String()))
	if err := logRequestDetails(req, envCfg, apiType, isStream); err != nil {
		closeRequestBody(apiType, req)
		return nil, fmt.Errorf("%w: %w", errRequestLog, err)
	}

	requestTimeout := time.Duration(settings.RequestTimeout) * time.Millisecond
	streamIdleTimeout := time.Duration(settings.StreamIdleTimeout) * time.Second
	if requestTimeoutOverride > 0 {
		requestTimeout = requestTimeoutOverride
		// 只有入口单独指定的超时（如生图 partial_images 间隔较长）放宽流式空闲超时；
		// 全局请求超时不放宽，普通流式请求始终按配置判定上游挂起。
		streamIdleTimeout = max(streamIdleTimeout, requestTimeoutOverride)
	}
	trace := networkTrace{headerLimit: max(headerTimeout, extended)}
	req = trace.attach(req)
	resp, err := httpclient.Send(req, httpclient.SendOptions{
		IsStream:                 isStream,
		Timeout:                  requestTimeout,
		ResponseHeaderTimeout:    headerTimeout,
		ExtendedHeaderTimeout:    extended,
		ProxyURL:                 proxyURL,
		InsecureSkipVerify:       upstream.InsecureSkipVerify,
		StreamIdleTimeout:        streamIdleTimeout,
		StreamContentIdleTimeout: time.Duration(settings.StreamContentIdleTimeout) * time.Second,
		StreamLabel:              apiType,
		HeadersPrepared:          true,
		ClassifyRateLimit:        true,
	})
	if err != nil && resp == nil && extended > headerTimeout && req.Context().Err() == nil && trace.timedOutWaitingForHeaders(isStream, err) {
		err = fmt.Errorf("%w: %w", errExtendedHeaderTimeout, err)
	}
	trace.record(req, resp, apiType, proxyURL != "")
	if err != nil {
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{
			RequestID: logger.RequestIDFromContext(req.Context()), AttemptID: logger.AttemptIDFromContext(req.Context()),
			Phase: logger.PhaseUpstreamError, APIType: apiType, Method: req.Method, URL: req.URL.String(), Body: err.Error(), Stream: isStream,
		})
		return nil, err
	}

	if resp != nil && resp.Body != nil {
		requestID := logger.RequestIDFromContext(req.Context())
		if requestID == "" {
			requestID = logger.NewRequestID()
		}
		urlText := ""
		if req.URL != nil {
			urlText = req.URL.String()
		}
		resp.Body = logger.CaptureResponseBody(resp.Body, logger.TrafficLog{
			RequestID:   requestID,
			AttemptID:   logger.AttemptIDFromContext(req.Context()),
			APIType:     apiType,
			Method:      req.Method,
			URL:         urlText,
			StatusCode:  resp.StatusCode,
			Stream:      isStream,
			HeadersJSON: logger.MaskedHeaderJSON(resp.Header),
		}.WithCapturePolicy(policy))
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{
			RequestID: requestID, AttemptID: logger.AttemptIDFromContext(req.Context()), Phase: logger.PhaseUpstreamHeaders,
			APIType: apiType, StatusCode: resp.StatusCode, Stream: isStream,
		})
	}

	return resp, nil
}

// logRequestDetails 记录准备发送给上游的请求。鉴权头会做掩码处理，
// 正文中的脱敏占位符会移除映射 ID，入库时还会省略图片和超大内容。
// 敏感数据检测由内容安全管线负责；调用方根据 settings.gateway 中的开关启用日志。
// 运行日志只输出定位信息，避免正文副本绕过结构化日志的保留期。
func logRequestDetails(req *http.Request, envCfg *config.EnvConfig, apiType string, isStream bool) error {
	policy := capturePolicy(req.Context(), envCfg)
	if policy.BodyState(false) != "" {
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{RequestID: logger.RequestIDFromContext(req.Context()), AttemptID: logger.AttemptIDFromContext(req.Context()), Phase: logger.PhaseUpstreamRequest, APIType: apiType, Method: req.Method, URL: req.URL.String(), Stream: isStream, OriginalBytes: int(max(0, req.ContentLength))})
		return nil
	}
	// 对请求头做敏感信息脱敏
	reqHeaders := make(map[string]string)
	for key, values := range req.Header {
		if len(values) > 0 {
			reqHeaders[key] = values[0]
		}
	}
	maskedReqHeaders := codec.MaskSensitiveHeaders(reqHeaders)
	var (
		reqHeadersJSON []byte
		err            error
	)
	if envCfg.RawLogOutput {
		reqHeadersJSON, err = json.Marshal(maskedReqHeaders)
	} else {
		reqHeadersJSON, err = json.MarshalIndent(maskedReqHeaders, "", "  ")
	}
	if err != nil {
		return fmt.Errorf("编码上游请求头日志失败: %w", err)
	}
	if envCfg.ShouldLog("debug") {
		log.Printf("[%s-Request-Headers] requestId=%s attemptId=%s 请求头已掩码保存到结构化日志", apiType, logger.RequestIDFromContext(req.Context()), logger.AttemptIDFromContext(req.Context()))
	}

	if req.Body != nil {
		var (
			bodyBytes     []byte
			preparedBody  string
			originalBytes int
			truncated     bool
		)
		if req.ContentLength > int64(policy.BodyLimit) {
			// 长度已知的超大正文无需读取；日志不消费实际转发的 reader。
			originalBytes = int(req.ContentLength)
			preparedBody = logbody.OmittedBodyWithLimit(originalBytes, policy.BodyLimit)
			truncated = true
		} else if prepared, ok := pipeline.PreparedRequestBody(req); ok {
			bodyBytes = prepared
			preparedBody, originalBytes, truncated = logbody.PrepareBodyWithLimit(bodyBytes, policy.BodyLimit)
		} else {
			reader := req.Body
			if req.GetBody != nil {
				copyReader, err := req.GetBody()
				if err != nil {
					return fmt.Errorf("获取上游请求日志正文失败: %w", err)
				}
				if copyReader == nil {
					return fmt.Errorf("获取上游请求日志正文失败: GetBody 返回空 reader")
				}
				reader = copyReader
			}
			var err error
			bodyBytes, err = utils.ReadAllWithLimit(reader, -1, int64(policy.BodyLimit))
			if req.GetBody != nil {
				err = errors.Join(err, reader.Close())
			} else {
				// 未提供 GetBody 时回放已消费的前缀，随后继续读原正文；关闭责任不变。
				req.Body = &prefixReadCloser{Reader: io.MultiReader(bytes.NewReader(bodyBytes), reader), Closer: reader}
			}
			if err != nil {
				return fmt.Errorf("读取上游请求正文失败: %w", err)
			}
			if len(bodyBytes) > policy.BodyLimit {
				// 只读取了前缀，不能把其长度冒充原始正文大小。
				preparedBody = logbody.OmittedBodyWithLimit(0, policy.BodyLimit)
				truncated = true
			} else {
				preparedBody, originalBytes, truncated = logbody.PrepareBodyWithLimit(bodyBytes, policy.BodyLimit)
			}
		}
		if envCfg.ShouldLog("debug") {
			log.Printf("[%s-Request-Body] requestId=%s attemptId=%s 原始正文 %d 字节，截断=%t；正文见结构化日志", apiType, logger.RequestIDFromContext(req.Context()), logger.AttemptIDFromContext(req.Context()), originalBytes, truncated)
		}
		requestID := logger.RequestIDFromContext(req.Context())
		urlText := ""
		if req.URL != nil {
			urlText = req.URL.String()
		}
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{
			RequestID:   requestID,
			AttemptID:   logger.AttemptIDFromContext(req.Context()),
			Stream:      isStream,
			Phase:       logger.PhaseUpstreamRequest,
			APIType:     apiType,
			Method:      req.Method,
			URL:         urlText,
			HeadersJSON: string(reqHeadersJSON),
		}.WithPreparedBody(preparedBody, originalBytes, truncated))
	}
	return nil
}
