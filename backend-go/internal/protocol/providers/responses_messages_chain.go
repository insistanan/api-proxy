// Messages → Responses 会话链：身份解析、历史边界、持久化和输出指纹。
package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/visionmedia"
	"log"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/protocol/types"
)

// applyPreviousResponseIDChain 在渠道开启 EnablePreviousResponseID 时，
// 若会话链状态可用且前缀指纹匹配，则仅发送 messages 后缀并带 previous_response_id。
//
// 重要：OpenAI 文档写明链上历史 input 仍会计费；此优化主要减传输体积、提升缓存亲和。
func applyPreviousResponseIDChain(
	req *claudeResponsesRequest,
	claudeReq *types.ClaudeRequest,
	upstream *conversion.ConversionOptions,
	conversationID string,
	model string,
	identity upstreamcontrol.Identity,
	chains ResponseChains,
) error {
	if chains == nil || conversationID == "" {
		return nil
	}
	state, ok := chains.Get(conversationID)
	if !ok || state.ResponseID == "" {
		return nil
	}
	if state.UpstreamIdentity != identity {
		// Messages 输入携带当前完整历史；换 URL/协议/Key 后清链并发送全量。
		chains.Clear(conversationID)
		return nil
	}

	// Full-history clients (Cursor) re-send the entire transcript every turn.
	// previous_response_id freezes old uncompacted server history forever while
	// cache_read climbs after client compact. NEVER attach chain for full-history
	// replays — only allow truly tiny incremental suffixes.
	if state.MessageCount > 0 {
		suffixLen := len(claudeReq.Messages) - state.MessageCount
		if suffixLen < 0 {
			// Client compact/summarize shortened history: clear chain so we never
			// re-attach pre-compact server-side context via previous_response_id.
			chains.Clear(conversationID)
			return nil
		}
		if state.MessageFingerprint != "" {
			currentPrefix := claudeReq.Messages[:state.MessageCount]
			prefixJSON, err := codec.CanonicalJSON(currentPrefix)
			if err != nil {
				return fmt.Errorf("生成会话链消息指纹失败: %w", err)
			}
			if chainFingerprint(prefixJSON) != state.MessageFingerprint {
				// 消息正文发生变化（包括客户端压缩/分支重写），旧的
				// Responses 链已经不能代表当前前缀，必须回退全量请求。
				chains.Clear(conversationID)
				return nil
			}
		}
		// Cursor always resends full body; any non-trivial growth should full-send.
		if suffixLen > 2 || len(claudeReq.Messages) > 8 {
			chains.Clear(conversationID)
			return nil
		}
	}

	// Model change: clear chain and resend the complete client history.
	if state.Model != "" && model != "" && state.Model != model {
		chains.Clear(conversationID)
		return nil
	}
	systemFingerprint := chainFingerprint(extractSystemText(claudeReq.System))
	toolsJSON, err := codec.CanonicalJSON(normalizeToolsForPromptCacheKey(claudeReq.Tools))
	if err != nil {
		return fmt.Errorf("生成会话链工具指纹失败: %w", err)
	}
	toolsFingerprint := chainFingerprint(toolsJSON)
	if state.SystemFingerprint != systemFingerprint || state.ToolsFingerprint != toolsFingerprint {
		chains.Clear(conversationID)
		return nil
	}
	if state.BaseURL != "" && responseChainBaseURL(upstream) != "" &&
		state.BaseURL != responseChainBaseURL(upstream) {
		// response ID 只在生成它的 Responses 上游及其兼容链路中有效。
		// 渠道切换后继续携带旧 ID 会把请求送进错误的服务端会话，或触发
		// 上游用旧链补回压缩前上下文。
		chains.Clear(conversationID)
		return nil
	}

	// Chain stores server-side history that was never re-compacted. Cap hard.
	const maxChainMessagesBeforeFullResend = 4
	if state.MessageCount >= maxChainMessagesBeforeFullResend {
		chains.Clear(conversationID)
		return nil
	}
	if state.MessageCount <= 0 {
		return nil
	}

	if len(claudeReq.Messages) <= state.MessageCount {
		// No new messages or history shortened: send the complete current payload without chain.
		if len(claudeReq.Messages) < state.MessageCount {
			chains.Clear(conversationID)
		}
		return nil
	}
	suffix := claudeReq.Messages[state.MessageCount:]
	if len(suffix) == 0 {
		return nil
	}
	includeThinking := upstream.IncludeHistoryThinking
	if suffix[0].Role == "assistant" {
		// Claude Messages 客户端会把上一轮 assistant response 放回完整
		// history。previous_response_id 已经包含同一 output，必须只跳过
		// 这一条 assistant 消息；否则每轮都会把上一轮正文/工具调用再注入
		// 服务端链，造成上下文和费用线性额外增长。
		outputFingerprint, err := claudeAssistantOutputFingerprint(suffix[0])
		if err != nil {
			return err
		}
		if outputFingerprint != state.OutputFingerprint {
			chains.Clear(conversationID)
			return nil
		}
		suffix = suffix[1:]
	}
	if len(suffix) == 0 {
		return nil
	}
	req.Input = claudeMessagesToResponsesInput(suffix, includeThinking)
	if len(req.Input) == 0 {
		return nil
	}
	req.PreviousResponseID = state.ResponseID
	return nil
}

func rememberResponsesChainFromBody(conversationID string, claudeReq *types.ClaudeRequest, upstream *conversion.ConversionOptions, model string, body []byte, identity upstreamcontrol.Identity, chains ResponseChains) {
	if chains == nil || conversationID == "" || len(body) == 0 || !upstream.EnablePreviousResponseID {
		return
	}
	responseID := gjson.GetBytes(body, "id").String()
	if responseID == "" {
		responseID = gjson.GetBytes(body, "response.id").String()
	}
	if responseID == "" {
		return
	}
	var response struct {
		Output []types.ResponsesItem `json:"output"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return
	}
	outputFingerprint, err := responsesAssistantOutputFingerprint(response.Output)
	if err == nil {
		err = rememberResponsesChain(conversationID, claudeReq, upstream, model, responseID,
			outputFingerprint, identity, chains)
	}
	if err != nil {
		chains.Clear(conversationID)
		log.Printf("[ResponsesChain] 登记会话链失败，已清链: %v", err)
	}
}

// rememberResponsesChain 将上游 response id 与当前 messages 指纹写入会话链。
func rememberResponsesChain(conversationID string, claudeReq *types.ClaudeRequest, upstream *conversion.ConversionOptions, model string, responseID, outputFingerprint string, identity upstreamcontrol.Identity, chains ResponseChains) error {
	if chains == nil || conversationID == "" || responseID == "" {
		return nil
	}
	if !upstream.EnablePreviousResponseID || outputFingerprint == "" {
		if outputFingerprint == "" {
			chains.Clear(conversationID)
		}
		return nil
	}
	// Full-history clients grow MessageCount without bound; remembering long histories
	// makes the next applyPreviousResponseIDChain attach a huge uncompacted server chain.
	// Only remember short sessions suitable for true incremental previous_response_id.
	if len(claudeReq.Messages) > 4 {
		chains.Clear(conversationID)
		return nil
	}

	messagesJSON, err := codec.CanonicalJSON(claudeReq.Messages)
	if err != nil {
		return fmt.Errorf("生成会话链消息指纹失败: %w", err)
	}
	toolsJSON, err := codec.CanonicalJSON(normalizeToolsForPromptCacheKey(claudeReq.Tools))
	if err != nil {
		return fmt.Errorf("生成会话链工具指纹失败: %w", err)
	}
	chains.Set(conversationID, upstreamcontrol.ResponseChainState{
		UpstreamIdentity:   identity,
		ResponseID:         responseID,
		MessageCount:       len(claudeReq.Messages),
		OutputFingerprint:  outputFingerprint,
		MessageFingerprint: chainFingerprint(messagesJSON),
		SystemFingerprint:  chainFingerprint(extractSystemText(claudeReq.System)),
		ToolsFingerprint:   chainFingerprint(toolsJSON),
		BaseURL:            responseChainBaseURL(upstream),
		Model:              model,
	})
	return nil
}

func claudeAssistantOutputFingerprint(message types.ClaudeMessage) (string, error) {
	rawItems := claudeAssistantMessageToResponsesItems(message, false)
	if len(rawItems) == 0 {
		return "", nil
	}
	data, err := json.Marshal(rawItems)
	if err != nil {
		return "", fmt.Errorf("序列化 assistant 输出失败: %w", err)
	}
	var items []types.ResponsesItem
	if err := json.Unmarshal(data, &items); err != nil {
		return "", fmt.Errorf("解析 assistant 输出失败: %w", err)
	}
	return responsesAssistantOutputFingerprint(items)
}

// responsesAssistantOutputFingerprint 只比较会被 Claude 客户端重放的正文和
// 工具调用，忽略 Responses 服务端专有的 reasoning、item id 和 status。
func responsesAssistantOutputFingerprint(items []types.ResponsesItem) (string, error) {
	visibleItems := make([]types.ResponsesItem, 0, len(items))
	var textParts []string
	flushText := func() {
		if len(textParts) == 0 {
			return
		}
		visibleItems = append(visibleItems, types.ResponsesItem{
			Type: "message", Role: "assistant",
			Content: []interface{}{map[string]interface{}{
				"type": "output_text", "text": strings.Join(textParts, ""),
			}},
		})
		textParts = nil
	}
	for _, item := range items {
		switch item.Type {
		case "message", "text":
			if text := responsesAssistantText(item.Content); text != "" {
				textParts = append(textParts, text)
			}
		case "function_call":
			flushText()
			callID := item.CallID
			if callID == "" {
				callID = strings.TrimPrefix(item.ID, "fc_")
				if callID == item.ID {
					callID = strings.TrimPrefix(item.ID, "ctc_")
				}
			}
			visibleItems = append(visibleItems, types.ResponsesItem{
				Type: "function_call", CallID: callID,
				Name: item.Name, Arguments: item.Arguments,
			})
		case "custom_tool_call":
			flushText()
			callID := item.CallID
			if callID == "" {
				callID = strings.TrimPrefix(item.ID, "ctc_")
			}
			args := codec.MustMarshal(map[string]interface{}{"input": responsesToolOutput(item.Content)})
			visibleItems = append(visibleItems, types.ResponsesItem{
				Type: "function_call", CallID: callID,
				Name: item.Name, Arguments: string(args),
			})
		}
	}
	flushText()
	if len(visibleItems) == 0 {
		return "", nil
	}
	normalized := make([]interface{}, 0, len(visibleItems))
	for _, item := range visibleItems {
		normalized = append(normalized, map[string]interface{}{
			"type": item.Type, "call_id": item.CallID,
			"name": item.Name, "arguments": normalizeResponseArguments(item.Arguments),
			"content": normalizeResponsesAssistantContent(item.Content),
		})
	}
	canonical, err := codec.CanonicalJSON(normalized)
	if err != nil {
		return "", fmt.Errorf("生成 assistant 输出指纹失败: %w", err)
	}
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:]), nil
}

func responsesAssistantText(content interface{}) string {
	if text, ok := content.(string); ok {
		return text
	}
	var parts []string
	for _, block := range visionmedia.NormalizeContentBlocks(content) {
		if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "")
}

func normalizeResponseArguments(arguments string) interface{} {
	if arguments == "" {
		return ""
	}
	var value interface{}
	if err := json.Unmarshal([]byte(arguments), &value); err == nil {
		return value
	}
	return arguments
}

func normalizeResponsesAssistantContent(content interface{}) interface{} {
	if text, ok := content.(string); ok {
		return []interface{}{map[string]interface{}{"type": "output_text", "text": text}}
	}
	blocks := visionmedia.NormalizeContentBlocks(content)
	if len(blocks) == 0 {
		return content
	}
	normalized := make([]interface{}, 0, len(blocks))
	for _, block := range blocks {
		if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
			normalized = append(normalized, map[string]interface{}{
				"type": "output_text", "text": text,
			})
			continue
		}
		normalized = append(normalized, block)
	}
	return normalized
}

func responseChainBaseURL(upstream *conversion.ConversionOptions) string {
	return strings.TrimRight(strings.TrimSpace(upstream.GetEffectiveBaseURL()), "/#")
}

func chainFingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
