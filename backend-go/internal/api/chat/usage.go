package chat

import (
	"bytes"
	"encoding/json"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

var (
	chatUsageKeyNeedle = []byte(`"usage"`)
	chatUsageEscNeedle = []byte(`\u`)
)

func extractChatUsage(bodyBytes []byte) *types.Usage {
	if !bytes.Contains(bodyBytes, chatUsageKeyNeedle) && !bytes.Contains(bodyBytes, chatUsageEscNeedle) {
		return nil
	}
	var envelope struct {
		Usage *struct {
			PromptTokens       int `json:"prompt_tokens"`
			CompletionTokens   int `json:"completion_tokens"`
			InputTokens        int `json:"input_tokens"`
			OutputTokens       int `json:"output_tokens"`
			TotalTokens        int `json:"total_tokens"`
			PromptTokenDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			InputTokenDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(bodyBytes, &envelope); err != nil || envelope.Usage == nil {
		return nil
	}

	cacheReadTokens := envelope.Usage.PromptTokenDetails.CachedTokens
	if cacheReadTokens <= 0 {
		cacheReadTokens = envelope.Usage.InputTokenDetails.CachedTokens
	}
	inputTokens := envelope.Usage.PromptTokens
	if inputTokens <= 0 {
		inputTokens = envelope.Usage.InputTokens
	}
	inputTotal, unattributed := tokenusage.SubsetCacheInput(inputTokens, cacheReadTokens)
	if cacheReadTokens > 0 {
		inputTokens = max(0, inputTokens-cacheReadTokens)
	}
	outputTokens := envelope.Usage.CompletionTokens
	if outputTokens <= 0 {
		outputTokens = envelope.Usage.OutputTokens
	}

	return &types.Usage{
		UnattributedCacheInput: unattributed,
		InputTotalTokens:       inputTotal,
		InputTokens:            inputTokens,
		OutputTokens:           outputTokens,
		CacheReadInputTokens:   cacheReadTokens,
		PromptTokens:           inputTokens,
		CompletionTokens:       outputTokens,
	}
}

func extractChatUsageFromSSELine(line string) *types.Usage {
	if !strings.Contains(line, `"usage"`) && !strings.Contains(line, `\u`) {
		return nil
	}
	data, ok := codec.SSEDataJSON(line)
	if !ok {
		return nil
	}
	return extractChatUsage([]byte(data))
}

func mergeChatUsage(current, next *types.Usage) *types.Usage {
	if next == nil {
		return current
	}
	if current == nil {
		return next
	}
	if next.InputTokens > 0 {
		current.InputTokens = next.InputTokens
	}
	if next.OutputTokens > 0 {
		current.OutputTokens = next.OutputTokens
	}
	// 总量与缓存读取来自同一份明细，一起覆盖：后一个 chunk prompt=0 而 cached>0 时，
	// 缓存无法归属，总量随之归 0，不能沿用上一个 chunk 的总量。
	if next.CacheReadInputTokens > 0 {
		current.CacheReadInputTokens = next.CacheReadInputTokens
		current.UnattributedCacheInput = next.UnattributedCacheInput
		current.InputTotalTokens = next.InputTotalTokens
	}
	if next.PromptTokens > 0 {
		current.PromptTokens = next.PromptTokens
	}
	if next.CompletionTokens > 0 {
		current.CompletionTokens = next.CompletionTokens
	}
	return current
}
