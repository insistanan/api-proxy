// Gemini SSE → Claude SSE 流式状态机（Messages 入口 → Gemini native 上游）。
//
// 从 gemini_stream.go 的 HandleStreamResponseCtx 巨型闭包重构为独立 struct。
// 行为契约（沿用既有实现 + 对照 cc-switch 的结构性修复）：
//   - 懒发送 message_start（首个带 model 的 chunk 时发出）。
//   - usage 抓取点必须在 candidates 守卫之前（第三方兼容网关会把终值放在只有
//     usageMetadata 的尾 chunk）；last-wins 覆盖（thinking 模型早期 chunk 只有
//     promptTokenCount/thoughtsTokenCount，first-wins 会把 output 锁在 0）。
//   - 定稿信号只认 candidate.finishReason；message_delta 延迟到流尾，只发一次，
//     保留 finishReason 之后到达的最终 usage。
//   - Gemini thought part 只登记 shadow / reasoning 缓存，绝不转换为客户端
//     可见的 thinking block（d70d8be 决策，与 Chat 上游同口径）。
//   - thoughtSignature shadow 收集逻辑保留（本项目特有：同 session 回放补签名）。
//   - 工具调用去重（兼容网关在多 chunk 重复发送同一完整 functionCall）。
package providers

import (
	"fmt"
	"log"
	"strings"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

// parseGeminiSSEDataLine 提取一行 SSE 的 data JSON 载荷；非 data 行返回 false。
func parseGeminiSSEDataLine(line string) (string, bool) {
	return codec.SSEDataJSON(strings.TrimSpace(line))
}

// geminiToClaudeStreamState 聚合一次 Gemini 上游流的全部转换状态。
// 单 goroutine 顺序使用，不加锁。
type geminiToClaudeStreamState struct {
	blocks claudeStreamBlocks

	// message_start 状态
	messageStartEmitted bool
	streamModel         string

	// 工具调用 / shadow 收集
	hasToolCall         bool
	shadowParts         []interface{}
	shadowToolCalls     []GeminiShadowToolCall
	seenStreamToolCalls map[string]struct{}
	reasoningText       strings.Builder
	assistantText       strings.Builder
	toolUseParts        []types.ClaudeContent

	// 上游真实 usage（抓取点在 candidates 守卫之前）
	geminiUsageState
	pendingStopReason string
	messageStopped    bool
	streamError       error
}

func newGeminiToClaudeStreamState() *geminiToClaudeStreamState {
	return &geminiToClaudeStreamState{
		seenStreamToolCalls: make(map[string]struct{}),
	}
}

// 普通响应和流式分片共用计数；流式缺失字段保留前值，显式零值覆盖前值。
type geminiUsageState struct {
	usageInput, usageInputTotal, usageOutput, usageThoughts, usageCacheRead int
	usageSeen                                                               bool
}

// captureUsage last-wins 覆盖，不能改成"首个非空生效"：thinking 模型的早期
// chunk 会给出只含 promptTokenCount/thoughtsTokenCount 的 usageMetadata（没有
// candidatesTokenCount），first-wins 会把 output_tokens 永久锁在 0。
func (s *geminiUsageState) captureUsage(chunk map[string]interface{}) {
	meta, ok := chunk["usageMetadata"].(map[string]interface{})
	if !ok {
		return
	}
	s.usageSeen = true
	if v, ok := meta["cachedContentTokenCount"].(float64); ok {
		s.usageCacheRead = int(v)
	}
	if v, ok := meta["promptTokenCount"].(float64); ok {
		// promptTokenCount 含 cachedContentTokenCount，扣除后才是新增输入。
		// 扣减口径收敛在 tokenusage.UncachedInputTokens（与非流式 ConvertResponse、
		// api/gemini、converters responses_stream 同一出处），含 <0 钳制防上游异常回包污染指标。
		s.usageInput = tokenusage.UncachedInputTokens(int(v), s.usageCacheRead)
		s.usageInputTotal = int(v)
	}
	if v, ok := meta["thoughtsTokenCount"].(float64); ok {
		s.usageThoughts = int(v)
	}
	// candidatesTokenCount 不含 thoughtsTokenCount，而 Anthropic 的 output_tokens
	// 含 thinking，合并口径收敛在 tokenusage.GeminiOutputTokens；不加就把 thinking
	// 模型的输出系统性低报（reasoning 重的场景缺口可达 86%），官方证据见
	// types.ClaudeOutputTokensDetails。
	//
	// thoughts 必须先于 candidates 赋值：同一个 meta 内相加要用本轮的 thoughts。
	// 只报 thoughts 不报 candidates 的早期 chunk，output 就等于 thoughts。
	if v, ok := meta["candidatesTokenCount"].(float64); ok {
		s.usageOutput = tokenusage.GeminiOutputTokens(int(v), s.usageThoughts)
	} else if s.usageThoughts > 0 {
		s.usageOutput = s.usageThoughts
	}
}

func (s *geminiUsageState) captureUsageGJSON(meta gjson.Result) {
	if !meta.IsObject() {
		return
	}
	s.usageSeen = true
	var hasPrompt, hasCandidates bool
	var promptVal, candidatesVal int
	meta.ForEach(func(k, v gjson.Result) bool {
		if v.Type != gjson.Number {
			return true
		}
		switch k.Str {
		case "cachedContentTokenCount":
			s.usageCacheRead = int(v.Float())
		case "promptTokenCount":
			hasPrompt = true
			promptVal = int(v.Float())
		case "thoughtsTokenCount":
			s.usageThoughts = int(v.Float())
		case "candidatesTokenCount":
			hasCandidates = true
			candidatesVal = int(v.Float())
		}
		return true
	})
	if hasPrompt {
		s.usageInput = tokenusage.UncachedInputTokens(promptVal, s.usageCacheRead)
		s.usageInputTotal = promptVal
	}
	if hasCandidates {
		s.usageOutput = tokenusage.GeminiOutputTokens(candidatesVal, s.usageThoughts)
	} else if s.usageThoughts > 0 {
		s.usageOutput = s.usageThoughts
	}
}

// buildMessageDeltaUsage 构造 message_delta 的 usage 负载。
// 上游没给 usageMetadata 时保持 0：不猜测、不用请求体估算（客户端每轮全量重发，
// 估算值会离真实输入差一个数量级），由流结束后的日志留痕。
func (s *geminiToClaudeStreamState) buildMessageDeltaUsage() map[string]interface{} {
	if !s.usageSeen {
		return map[string]interface{}{"output_tokens": 0}
	}
	usage := map[string]interface{}{
		"input_tokens":  s.usageInput,
		"output_tokens": s.usageOutput,
	}
	if s.usageCacheRead > 0 {
		usage["cache_read_input_tokens"] = s.usageCacheRead
	}
	// 已计入 output_tokens，这里只作拆分展示，客户端不得再求和。
	if s.usageThoughts > 0 {
		usage["output_tokens_details"] = map[string]interface{}{
			"thinking_tokens": s.usageThoughts,
		}
	}
	return usage
}

// emitMessageDelta 定稿事件（stop_reason + usage），只发一次。
func (s *geminiToClaudeStreamState) emitMessageDelta(stopReason string) string {
	return sse.ClaudeFinish(stopReason, s.buildMessageDeltaUsage())
}

// ProcessChunk 处理一个上游 SSE data JSON，返回要发给客户端的 Claude SSE 事件。
func (s *geminiToClaudeStreamState) ProcessChunk(jsonStr string) []string {
	root, candidate, hasCandidate, ok := s.decodeChunk(jsonStr)
	if !ok {
		return nil
	}
	// 定稿后仍可接收纯 usage 尾包，不再接收正文或工具调用。
	if s.pendingStopReason != "" {
		s.captureUsageGJSON(root.Get("usageMetadata"))
		return nil
	}

	var out []string

	// 首次收到有效 chunk 时，提取 model 并发送 message_start
	if !s.messageStartEmitted {
		out = append(out, s.startMessageGJSON(root))
	}

	// usage 抓取必须在 candidates 守卫之前（见 struct 注释）。
	s.captureUsageGJSON(root.Get("usageMetadata"))

	if !hasCandidate {
		return out
	}

	parts := candidate.Get("content.parts")
	if parts.IsArray() {
		parts.ForEach(func(_, part gjson.Result) bool {
			if !part.IsObject() {
				return true
			}
			// 处理 thinking/thought 内容（Gemini 2.5 thinking 模型）。
			// 思考只登记到代理内部缓存，绝不转换为客户端可重放的
			// Claude thinking block。
			if isGeminiThoughtPartGJSON(part) {
				if thought := part.Get("text"); thought.Type == gjson.String && thought.Str != "" {
					s.reasoningText.WriteString(thought.Str)
				}
				return true
			}

			if text := part.Get("text"); text.Type == gjson.String {
				out = s.processTextPartGJSON(out, part, text.Str)
			}
			if fc := part.Get("functionCall"); fc.IsObject() {
				out = s.processFunctionCallPartGJSON(out, part, fc)
				if s.streamError != nil {
					return false
				}
			}
			return true
		})
		if s.streamError != nil {
			return nil
		}
	}

	// 处理结束原因
	if fr := candidate.Get("finishReason"); fr.Type == gjson.String && fr.Str != "" {
		stopReason, err := geminiStopReasonFromFinish(fr.Str, s.hasToolCall)
		if err != nil {
			s.streamError = fmt.Errorf("%w: %w", codec.ErrResponseConversion, err)
			return nil
		}
		out = s.blocks.text.stop(out)
		s.pendingStopReason = stopReason
	}

	return out
}

// decodeChunk 单次 gjson 校验并解析上游 chunk；失败时写入 streamError 并返回 ok=false。
func (s *geminiToClaudeStreamState) decodeChunk(jsonStr string) (gjson.Result, gjson.Result, bool, bool) {
	if s.streamError != nil || s.messageStopped {
		return gjson.Result{}, gjson.Result{}, false, false
	}
	if !gjson.Valid(jsonStr) {
		s.streamError = fmt.Errorf("%w：解析 Gemini SSE 数据失败: 无效 JSON", codec.ErrInvalidEvent)
		return gjson.Result{}, gjson.Result{}, false, false
	}
	root := gjson.Parse(jsonStr)
	if !root.IsObject() {
		s.streamError = fmt.Errorf("%w：上游 Gemini SSE 数据不是 JSON 对象", codec.ErrInvalidEvent)
		return gjson.Result{}, gjson.Result{}, false, false
	}
	if err := contract.ResponseContentResult("gemini", root); err != nil {
		s.streamError = contract.ResponseValidationError(codec.ErrInvalidEvent, err)
		return gjson.Result{}, gjson.Result{}, false, false
	}
	if errNode := root.Get("error"); errNode.Exists() && errNode.Type != gjson.Null {
		s.streamError = NewUpstreamStreamFailedError(isStreamModelCapacity(jsonStr), jsonStr)
		return gjson.Result{}, gjson.Result{}, false, false
	}
	var firstCandidate gjson.Result
	candidateCount := 0
	if candidates := root.Get("candidates"); candidates.IsArray() {
		candidates.ForEach(func(_, v gjson.Result) bool {
			if candidateCount == 0 {
				firstCandidate = v
			}
			candidateCount++
			return candidateCount < 2
		})
		if candidateCount > 1 {
			s.streamError = fmt.Errorf("%w：Gemini 转 Messages 不支持多个 candidate", codec.ErrResponseConversion)
			return gjson.Result{}, gjson.Result{}, false, false
		}
		if candidateCount == 1 {
			if !firstCandidate.IsObject() {
				s.streamError = fmt.Errorf("%w：Gemini candidate 必须是对象", codec.ErrInvalidEvent)
				return gjson.Result{}, gjson.Result{}, false, false
			}
			if idx := firstCandidate.Get("index"); idx.Exists() && idx.Type != gjson.Null && (idx.Type != gjson.Number || idx.Float() != 0) {
				s.streamError = contract.CandidateIndexError(idx, "Gemini 转 Messages")
				return gjson.Result{}, gjson.Result{}, false, false
			}
		}
	}
	return root, firstCandidate, candidateCount == 1, true
}

func (s *geminiToClaudeStreamState) startMessageGJSON(root gjson.Result) string {
	if m := root.Get("model"); m.Type == gjson.String {
		s.streamModel = m.Str
	}
	s.messageStartEmitted = true
	return sse.ClaudeStart(fmt.Sprintf("msg_%s", uuid.New().String()), s.streamModel, map[string]interface{}{"input_tokens": 0, "output_tokens": 1})
}

func isGeminiThoughtPartGJSON(part gjson.Result) bool {
	thought := part.Get("thought")
	if thought.Type == gjson.True {
		return true
	}
	if thought.Type == gjson.String {
		return thought.Str != "" && thought.Str != "false"
	}
	return false
}

func extractGeminiThoughtSignatureGJSON(part, fc gjson.Result) string {
	for _, key := range [...]string{"thoughtSignature", "thought_signature"} {
		if sig := part.Get(key); sig.Type == gjson.String && sig.Str != "" {
			return sig.Str
		}
	}
	for _, key := range [...]string{"thoughtSignature", "thought_signature"} {
		if sig := fc.Get(key); sig.Type == gjson.String && sig.Str != "" {
			return sig.Str
		}
	}
	return ""
}

func (s *geminiToClaudeStreamState) processTextPartGJSON(out []string, part gjson.Result, text string) []string {
	out = s.blocks.text.start(out, &s.blocks, sse.ClaudeTextStart)
	if text != "" {
		s.assistantText.WriteString(text)
		shadowPart := make(map[string]interface{}, 2)
		part.ForEach(func(k, v gjson.Result) bool {
			shadowPart[k.Str] = v.Value()
			return true
		})
		s.shadowParts = append(s.shadowParts, shadowPart)
	}
	return append(out, sse.ClaudeText(s.blocks.text.index, text))
}

func (s *geminiToClaudeStreamState) processFunctionCallPartGJSON(out []string, part, fc gjson.Result) []string {
	var name, streamToolCallKey string
	if n := fc.Get("name"); n.Type == gjson.String {
		name = n.Str
	}
	if idNode := fc.Get("id"); idNode.Type == gjson.String {
		streamToolCallKey = idNode.Str
	}
	if _, exists := s.seenStreamToolCalls[streamToolCallKey]; streamToolCallKey != "" && exists {
		// Gemini 兼容网关可能在多个 chunk 重复发送同一个完整
		// functionCall。它不是参数 delta，不能重复转成多个
		// Claude tool_use 或 shadow tool call。
		return out
	}
	var args interface{}
	if rawArgs := fc.Get("args"); rawArgs.Exists() {
		parsedArgs, err := contract.Arguments(rawArgs.Raw, name)
		if err != nil {
			s.streamError = fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
			return nil
		}
		args = parsedArgs
	}
	if streamToolCallKey != "" {
		s.seenStreamToolCalls[streamToolCallKey] = struct{}{}
	}
	out = s.blocks.text.stop(out)

	toolUseBlockIndex := s.blocks.takeIndex()
	id := streamToolCallKey
	if id == "" {
		id = synthesizeGeminiToolCallID()
	}
	s.hasToolCall = true
	shadowFC := make(map[string]interface{}, 3)
	fc.ForEach(func(k, v gjson.Result) bool {
		if k.Str == "args" {
			shadowFC["args"] = args
		} else {
			shadowFC[k.Str] = v.Value()
		}
		return true
	})
	shadowFC["id"] = id
	shadowPart := make(map[string]interface{}, 2)
	part.ForEach(func(k, v gjson.Result) bool {
		if k.Str == "functionCall" {
			shadowPart["functionCall"] = shadowFC
		} else {
			shadowPart[k.Str] = v.Value()
		}
		return true
	})
	s.shadowParts = append(s.shadowParts, shadowPart)
	s.shadowToolCalls = append(s.shadowToolCalls, GeminiShadowToolCall{
		ID:               id,
		Name:             name,
		Args:             args,
		ThoughtSignature: extractGeminiThoughtSignatureGJSON(part, fc),
	})
	s.toolUseParts = append(s.toolUseParts, types.ClaudeContent{
		Type:  "tool_use",
		ID:    id,
		Name:  name,
		Input: args,
	})
	return append(out, processToolUsePart(id, name, args, toolUseBlockIndex)...)
}

// Finish 只负责流终态与关块，缓存登记由 provider 在交付后处理。
func (s *geminiToClaudeStreamState) Finish() []string {
	if s.streamError != nil || s.pendingStopReason == "" || s.messageStopped {
		return nil
	}
	s.messageStopped = true
	// 确保流结束时关闭任何未关闭的文本块
	out := s.blocks.text.stop(nil)
	out = append(out, s.emitMessageDelta(s.pendingStopReason))

	// usage 失配留痕：两种情况都会让客户端与指标看到 0，必须能从日志查出来，
	// 不允许静默当成"这一轮真的是 0 token"。
	switch {
	case !s.usageSeen:
		log.Printf("[Gemini-Stream-Token] 警告: 上游整条流未提供 usageMetadata, usage 记为 0")
	}

	out = append(out, sse.ClaudeStop())
	return out
}
