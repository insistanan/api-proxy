package converters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/prompt"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
)

const (
	ResponsesUpstreamOpenAI    = "openai"
	ResponsesUpstreamClaude    = "claude"
	ResponsesUpstreamResponses = "responses"
	ResponsesUpstreamGemini    = "gemini"
)

// ConvertResponsesRequestToUpstream converts a Responses entry request to the target upstream protocol.
// upstream may be nil (tests); when set it drives history-thinking and prompt_cache_key options.
func ConvertResponsesRequestToUpstream(serviceType string, model string, bodyBytes []byte, stream bool, sess *types.Session, req *types.ResponsesRequest, source conversion.ConversionSource) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if serviceType != ResponsesUpstreamResponses {
		strippedBody, removed, err := stripHostedToolsForConvertedUpstream(bodyBytes)
		if err != nil {
			return nil, err
		}
		if removed > 0 {
			bodyBytes = strippedBody
			if req != nil {
				var parsed types.ResponsesRequest
				if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
					return nil, fmt.Errorf("解析移除内置搜索后的 Responses 请求失败: %w", err)
				}
				// 清理工具只重读客户端内容，不能撤销入口已完成的模型映射。
				parsed.Model = req.Model
				parsed.TransformerMetadata = req.TransformerMetadata
				*req = parsed
			}
			log.Printf("[ResponsesCompatibility] 目标协议 %s 无法执行内置联网搜索，已移除 %d 处工具定义、历史或约束并继续", serviceType, removed)
		}
		filteredSess, sessionRemoved := stripHostedToolsFromSession(sess)
		if sessionRemoved > 0 {
			sess = filteredSess
			log.Printf("[ResponsesCompatibility] 目标协议 %s 无法重放内置联网搜索，已从会话历史移除 %d 项", serviceType, sessionRemoved)
		}
	}
	if serviceType != ResponsesUpstreamResponses && req != nil &&
		respitems.ResponsesItemsContainCompactionFromInput(req.Input) {
		// 非原生 Responses 上游没有 previous_response_id 语义。当前 input
		// 已经是客户端提供的新历史根时，禁止任何协议转换器再把旧 session
		// 追加到它前面；provider 会同步删除请求中的旧链字段。
		sess = nil
	}
	if serviceType != ResponsesUpstreamResponses && req != nil {
		// 校验得到的 item 供后续转换复用；调用方仍持有原始请求。
		parsed := *req
		req = &parsed
		if err := validateResponsesConversion(req, sess, bodyBytes, serviceType); err != nil {
			return nil, err
		}
	}
	switch serviceType {
	case ResponsesUpstreamResponses:
		return convertResponsesPassthroughRequestWithSession(model, bodyBytes, upstream, sess, req)
	case ResponsesUpstreamOpenAI:
		return convertResponsesRequestToOpenAIChat(model, bodyBytes, stream, sess, req, upstream)
	case ResponsesUpstreamClaude:
		return convertResponsesRequestToClaude(sess, req, upstream)
	case ResponsesUpstreamGemini:
		if req == nil {
			return nil, fmt.Errorf("Responses -> Gemini 请求转换缺少解析后的请求")
		}
		return ConvertResponsesToGeminiRequest(model, sess, req)
	default:
		return nil, fmt.Errorf("Responses 上游 serviceType %q 不支持", serviceType)
	}
}

// ConvertUpstreamResponseToResponses 将上游非流式响应转换为 Responses 响应。
func ConvertUpstreamResponseToResponses(serviceType string, originalRequestJSON []byte, upstreamResponseJSON []byte, sessionID string, toolContexts ...*ResponseToolContext) (*types.ResponsesResponse, error) {
	if err := contract.ValidateResponse(serviceType, upstreamResponseJSON); err != nil {
		return nil, err
	}
	switch serviceType {
	case ResponsesUpstreamResponses:
		var response types.ResponsesResponse
		if err := json.Unmarshal(upstreamResponseJSON, &response); err != nil {
			return nil, fmt.Errorf("解析 Responses 响应失败: %w", err)
		}
		// 只把用量映射到统一口径，未知输出字段保留原始 JSON 数字精度。
		if usageRaw := gjson.GetBytes(upstreamResponseJSON, "usage"); usageRaw.Exists() && usageRaw.Type != gjson.Null {
			var usageMap map[string]interface{}
			if err := json.Unmarshal([]byte(usageRaw.Raw), &usageMap); err != nil {
				return nil, err
			}
			response.Usage = ExtractUsageMetrics(usageMap)
		}
		return &response, nil
	case ResponsesUpstreamOpenAI:
		converted, err := convertOpenAIChatToResponsesNonStreamValidated(originalRequestJSON, upstreamResponseJSON, toolContexts...)
		if err != nil {
			return nil, err
		}
		var resp types.ResponsesResponse
		if err := json.Unmarshal([]byte(converted), &resp); err != nil {
			return nil, fmt.Errorf("转换 OpenAI Chat 响应失败: %w", err)
		}
		completion, err := contract.Finish("openai", gjson.GetBytes(upstreamResponseJSON, "choices.0.finish_reason").String())
		if err != nil {
			return nil, err
		}
		for _, item := range resp.Output {
			if item.Type == "function_call" {
				if err := contract.ValidateArguments(item.Arguments, item.CallID); err != nil {
					return nil, fmt.Errorf("%w: %w", codec.ErrInvalidResponse, err)
				}
			}
		}
		applyResponseCompletion(&resp, completion)
		return &resp, nil
	case ResponsesUpstreamClaude:
		respMap, err := JSONToMap(upstreamResponseJSON)
		if err != nil {
			return nil, fmt.Errorf("解析 Claude 响应失败: %w", err)
		}
		resp, err := ClaudeResponseToResponses(respMap, sessionID)
		if err != nil {
			return nil, err
		}
		context := responseTools(originalRequestJSON, toolContexts...)
		for i, item := range resp.Output {
			restored, err := restoreResponseToolItem(item, context)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", codec.ErrInvalidResponse, err)
			}
			resp.Output[i] = restored
		}
		completion, err := contract.Finish("claude", gjson.GetBytes(upstreamResponseJSON, "stop_reason").String())
		if err != nil {
			return nil, err
		}
		applyResponseCompletion(resp, completion)
		return resp, nil
	case ResponsesUpstreamGemini:
		return ConvertGeminiResponseToResponses(originalRequestJSON, upstreamResponseJSON, toolContexts...)
	default:
		return nil, fmt.Errorf("Responses 上游 serviceType %q 不支持", serviceType)
	}
}

// ConvertUpstreamStreamLineToResponses 将单行上游 SSE 转换为 Responses SSE。
func ConvertUpstreamStreamLineToResponses(ctx context.Context, serviceType string, model string, originalRequestJSON []byte, line []byte, state *any, toolContexts ...*ResponseToolContext) ([]string, error) {
	payload, isData := codec.ParseSSEDataLineBytes(line)
	if isData {
		if string(payload) == codec.SSEDoneMarker {
			switch serviceType {
			case ResponsesUpstreamResponses:
				return []string{strings.TrimRight(string(line), "\r\n") + "\n\n"}, nil
			case ResponsesUpstreamOpenAI:
				return convertOpenAIChatDoneToResponses(originalRequestJSON, state)
			case ResponsesUpstreamClaude, ResponsesUpstreamGemini:
				return nil, nil
			default:
				return nil, fmt.Errorf("Responses 上游 serviceType %q 不支持", serviceType)
			}
		}
		if len(payload) > 0 {
			if !gjson.ValidBytes(payload) {
				return nil, fmt.Errorf("%w：上游 %s SSE 数据不是有效 JSON 对象", codec.ErrInvalidEvent, serviceType)
			}
			root := gjson.ParseBytes(payload)
			if !root.IsObject() {
				return nil, fmt.Errorf("%w：上游 %s SSE 数据不是有效 JSON 对象", codec.ErrInvalidEvent, serviceType)
			}
			if serviceType == ResponsesUpstreamResponses {
				return []string{strings.TrimRight(string(line), "\r\n") + "\n\n"}, nil
			}
			if err := contract.ResponseContentResult(serviceType, root); err != nil {
				return nil, contract.ResponseValidationError(codec.ErrInvalidEvent, err)
			}
			if root.Get("type").String() == "error" ||
				(root.Get("error").Exists() && root.Get("error").Type != gjson.Null) {
				return sse.EncodeAll([]sse.Event{{Name: "response.failed", Payload: sse.ResponsesLifecycle{
					Type: "response.failed", Response: map[string]interface{}{"error": root.Value()},
				}}}), nil
			}
			switch serviceType {
			case ResponsesUpstreamOpenAI:
				return convertOpenAIChatRootToResponses(originalRequestJSON, root, state, toolContexts...)
			case ResponsesUpstreamClaude:
				return convertClaudeRootToResponses(model, originalRequestJSON, root, state, toolContexts...)
			case ResponsesUpstreamGemini:
				return convertGeminiPayloadToResponses(model, originalRequestJSON, payload, state, toolContexts...)
			default:
				return nil, fmt.Errorf("Responses 上游 serviceType %q 不支持", serviceType)
			}
		}
	}
	switch serviceType {
	case ResponsesUpstreamResponses:
		return []string{strings.TrimRight(string(line), "\r\n") + "\n\n"}, nil
	case ResponsesUpstreamOpenAI:
		out := ConvertOpenAIChatToResponses(ctx, model, originalRequestJSON, nil, line, state, toolContexts...)
		if st, ok := (*state).(*chatToResponsesState); ok && st.Err != nil {
			return nil, st.Err
		}
		return out, nil
	case ResponsesUpstreamClaude:
		return ConvertClaudeStreamToResponses(ctx, model, originalRequestJSON, line, state, toolContexts...)
	case ResponsesUpstreamGemini:
		return ConvertGeminiStreamToResponses(ctx, model, originalRequestJSON, line, state, toolContexts...)
	default:
		return nil, fmt.Errorf("Responses 上游 serviceType %q 不支持", serviceType)
	}
}

// FinishUpstreamStreamToResponses 在读取结束时定稿，保留 finish_reason 之后的 usage。
// 没有协议定稿信号时返回空事件，由 handler 根据读取结果判定截断或空响应。
func FinishUpstreamStreamToResponses(serviceType string, originalRequestJSON []byte, state *any) ([]string, error) {
	switch serviceType {
	case ResponsesUpstreamOpenAI:
		if st, ok := (*state).(*chatToResponsesState); ok && st.FinishPending {
			out := st.generateCompletedEvents(originalRequestJSON)
			return sse.EncodeAll(out), st.Err
		}
	case ResponsesUpstreamGemini:
		if st, ok := (*state).(*responsesStreamState); ok && st.FinishPending {
			out := st.closeAllBlocks()
			out = append(out, st.completed(originalRequestJSON)...)
			return sse.EncodeAll(out), st.Err
		}
	case ResponsesUpstreamClaude, ResponsesUpstreamResponses:
		// 这两种协议已经在显式终止事件处定稿。
	default:
		return nil, fmt.Errorf("Responses 上游 serviceType %q 不支持", serviceType)
	}
	return nil, nil
}

func convertResponsesPassthroughRequest(model string, bodyBytes []byte, source conversion.ConversionSource) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	return convertResponsesPassthroughRequestWithSession(model, bodyBytes, upstream, nil, nil)
}

// convertResponsesPassthroughRequestWithSession 保留 Responses 原始 item 的全部扩展
// 字段，只在 previous_response_id 对应的本地 session 能确认客户端重放了完整历史时，
// 从 input 数组裁掉已经存在于服务端链上的前缀。这样不会把客户端的工具结果、图片
// 或 encrypted_content 重新编码成代理内部结构，也不会误删只发送新增后缀的正常请求。
func convertResponsesPassthroughRequestWithSession(
	model string,
	bodyBytes []byte,
	source conversion.ConversionSource,
	sess *types.Session,
	req *types.ResponsesRequest,
) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if !gjson.ValidBytes(bodyBytes) {
		return nil, fmt.Errorf("透传模式下解析请求失败: 请求体不是有效 JSON")
	}

	result := bodyBytes
	var err error

	// 只原位修改顶层字段，避免为模型映射重排整份 Responses 请求或破坏原始字节格式。
	if model != "" && gjson.GetBytes(result, "model").String() != model {
		result, err = sjson.SetBytes(result, "model", model)
		if err != nil {
			return nil, fmt.Errorf("透传模式下修改 model 失败: %w", err)
		}
	}

	if upstream != nil && upstream.DisablePromptCacheKey {
		if gjson.GetBytes(result, "prompt_cache_key").Exists() {
			result, err = sjson.DeleteBytes(result, "prompt_cache_key")
			if err != nil {
				return nil, fmt.Errorf("透传模式下删除 prompt_cache_key 失败: %w", err)
			}
		}
		if gjson.GetBytes(result, "prompt_cache_retention").Exists() {
			result, err = sjson.DeleteBytes(result, "prompt_cache_retention")
			if err != nil {
				return nil, fmt.Errorf("透传模式下删除 prompt_cache_retention 失败: %w", err)
			}
		}
	}

	if req != nil && strings.TrimSpace(req.PreviousResponseID) != "" {
		result, err = trimResponsesPassthroughInput(result, req, sess)
		if err != nil {
			return nil, err
		}
	}

	return result, nil
}

func trimResponsesPassthroughInput(bodyBytes []byte, req *types.ResponsesRequest, sess *types.Session) ([]byte, error) {
	if req == nil || req.Input == nil {
		return bodyBytes, nil
	}

	input := gjson.GetBytes(bodyBytes, "input")
	if !input.Exists() || !input.IsArray() {
		return bodyBytes, nil
	}

	var rawItems []json.RawMessage
	if err := json.Unmarshal([]byte(input.Raw), &rawItems); err != nil {
		return nil, fmt.Errorf("透传模式下解析 input 数组失败: %w", err)
	}
	if len(rawItems) == 0 {
		return bodyBytes, nil
	}
	if respitems.ResponsesRawItemsContainCompaction(rawItems) {
		// compaction item 已经是新的上下文根。继续携带旧的
		// previous_response_id 会把压缩前的服务端链和压缩 item 叠加发送，
		// 这是压缩后上下文迅速恢复到旧长度的直接原因。
		trimmed, err := sjson.DeleteBytes(bodyBytes, "previous_response_id")
		if err != nil {
			return nil, fmt.Errorf("透传模式下删除压缩后的 previous_response_id 失败: %w", err)
		}
		return trimmed, nil
	}
	if sess == nil || len(sess.Messages) == 0 {
		return bodyBytes, nil
	}
	prefixEnd, ok := respitems.ResponsesItemsPrefixMatchRaw(sess.Messages, rawItems)
	if !ok {
		return bodyBytes, nil
	}

	suffix := rawItems[prefixEnd:]
	if suffix == nil {
		suffix = []json.RawMessage{}
	}
	suffixJSON, err := json.Marshal(suffix)
	if err != nil {
		return nil, fmt.Errorf("透传模式下序列化 input 后缀失败: %w", err)
	}
	trimmed, err := sjson.SetRawBytes(bodyBytes, "input", suffixJSON)
	if err != nil {
		return nil, fmt.Errorf("透传模式下裁剪重复 input 失败: %w", err)
	}
	return trimmed, nil
}

func convertResponsesRequestToOpenAIChat(model string, bodyBytes []byte, stream bool, sess *types.Session, req *types.ResponsesRequest, source conversion.ConversionSource) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if err := ValidateResponsesToOpenAIChatRequest(bodyBytes); err != nil {
		return nil, err
	}
	if req != nil && respitems.ResponsesItemsContainCompactionFromInput(req.Input) {
		return nil, &types.UnsupportedProtocolError{Err: fmt.Errorf("Responses compaction item 只能由 Responses 原生上游处理，无法转换为 OpenAI Chat")}
	}

	conversionBody := bodyBytes
	if history := sessionResponseItems(sess); req != nil && len(history) > 0 {
		currentItems, err := parseResponsesInput(req.Input)
		if err != nil {
			return nil, fmt.Errorf("解析 Responses input 失败: %w", err)
		}
		mergedItems, err := mergeResponsesConversionHistory(history, currentItems, "OpenAI Chat")
		if err != nil {
			return nil, err
		}
		conversionBody, err = sjson.SetBytes(bodyBytes, "input", mergedItems)
		if err != nil {
			return nil, fmt.Errorf("构建 OpenAI Chat 合并 input 失败: %w", err)
		}
		// 历史条目没有经过上面的入口校验，转换前要再验一次。
		if err := ValidateResponsesToOpenAIChatRequest(conversionBody); err != nil {
			return nil, err
		}
	}
	chatReq, err := buildResponsesChatRequest(model, gjson.ParseBytes(conversionBody), stream)
	if err != nil {
		return nil, err
	}
	messages := chatReq["messages"].([]map[string]any)
	if upstream != nil && upstream.RequireReasoningContent {
		for index, message := range messages {
			if message["role"] == "assistant" && message["reasoning_content"] == nil {
				return nil, &types.ReasoningHistoryError{Message: fmt.Sprintf("assistant 历史消息 %d 缺少原始 reasoning_content，Responses 摘要或加密推理不能替代原文；请回传原始推理或开启新会话", index+1)}
			}
		}
	}

	if format, err := parseResponsesTextFormat(gjson.GetBytes(bodyBytes, "text").Value()); err != nil {
		return nil, err
	} else if format != nil {
		chatReq["response_format"] = format.toChatResponseFormat()
	}

	// prompt_cache_key: stable model+instructions+tools fingerprint; respect DisablePromptCacheKey.
	if upstream == nil || !upstream.DisablePromptCacheKey {
		if existing, _ := chatReq["prompt_cache_key"].(string); strings.TrimSpace(existing) == "" {
			key, err := buildResponsesChatPromptCacheKey(model, chatReq, upstream)
			if err != nil {
				return nil, err
			}
			chatReq["prompt_cache_key"] = key
		}
	} else {
		delete(chatReq, "prompt_cache_key")
	}

	out, err := codec.MarshalJSONNoEscape(chatReq)
	if err != nil {
		return nil, fmt.Errorf("序列化 OpenAI Chat 请求失败: %w", err)
	}
	return out, nil
}

func buildResponsesChatPromptCacheKey(model string, chatReq map[string]interface{}, source conversion.ConversionSource) (string, error) {
	upstream := conversion.ConversionOptionsOf(source)
	channel := ""
	baseURL := ""
	if upstream != nil {
		channel = strings.TrimSpace(upstream.Name)
		baseURL = strings.TrimRight(upstream.GetEffectiveBaseURL(), "/#")
	}
	instructions := ""
	for _, message := range chatReq["messages"].([]map[string]any) {
		if message["role"] == "system" {
			if text, ok := message["content"].(string); ok {
				instructions = text
				break
			}
		}
	}
	stableParts := map[string]interface{}{
		"protocol":     "responses-to-openai-chat-v1",
		"model":        model,
		"channel":      channel,
		"baseURL":      baseURL,
		"instructions": instructions,
		"tools":        chatReq["tools"],
	}
	canonical, err := codec.CanonicalJSON(stableParts)
	if err != nil {
		return "", fmt.Errorf("生成 prompt_cache_key 失败: %w", err)
	}
	sum := sha256.Sum256([]byte(canonical))
	return "resp-chat-" + hex.EncodeToString(sum[:])[:24], nil
}

func convertResponsesRequestToClaude(sess *types.Session, req *types.ResponsesRequest, source conversion.ConversionSource) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	convertedReq, err := ResponsesToClaudeRequest(sess, req, upstream)
	if err != nil {
		return nil, fmt.Errorf("转换请求失败: %w", err)
	}
	convertedBytes, err := codec.MarshalJSONNoEscape(convertedReq)
	if err != nil {
		return nil, fmt.Errorf("序列化Claude请求失败: %w", err)
	}
	if upstream == nil || !upstream.DisablePromptCacheInjection {
		injectedBytes, _, _ := prompt.InjectPromptCacheBreakpoints(convertedBytes)
		return injectedBytes, nil
	}
	return convertedBytes, nil
}

func ResponsesRequestStream(bodyBytes []byte) bool {
	return gjson.GetBytes(bodyBytes, "stream").Bool()
}
