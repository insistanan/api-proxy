package providers

import (
	"testing"

	"insistanan/api-proxy/internal/protocol/types"

	"github.com/stretchr/testify/require"
)

// 转换到 Messages 后 input_tokens 只剩未缓存余量，上游报告的总量须随用量交给日志、指标与账本。
func TestConvertToClaudeResponseKeepsUpstreamInputTotal(t *testing.T) {
	tests := []struct {
		name     string
		provider Provider
		body     string
	}{
		{
			name:     "Chat上游",
			provider: &OpenAIProvider{},
			body:     `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":600}}}`,
		},
		{
			name:     "Gemini上游",
			provider: &GeminiProvider{},
			body:     `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":600,"candidatesTokenCount":20}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := tt.provider.ConvertToClaudeResponse(&types.ProviderResponse{Body: []byte(tt.body)})
			require.NoError(t, err, "ConvertToClaudeResponse: %v", err)
			u := resp.Usage
			require.False(t, u.InputTokens != 400 || u.CacheReadInputTokens != 600 || u.InputTotalTokens != 1000, "usage = %+v, want input=400 cacheRead=600 inputTotal=1000", u)
		})
	}
}

func TestGeminiUsage_PartialChunksAndExplicitZero(t *testing.T) {
	state := newGeminiToClaudeStreamState()
	for _, tc := range []struct {
		body                         string
		input, total, output, cached int
	}{
		{`{"promptTokenCount":100,"cachedContentTokenCount":40,"thoughtsTokenCount":7}`, 60, 100, 7, 40},
		{`{"candidatesTokenCount":20}`, 60, 100, 27, 40},
		{`{"cachedContentTokenCount":50}`, 60, 100, 7, 50},
		{`{"promptTokenCount":120,"candidatesTokenCount":30}`, 70, 120, 37, 50},
		{`{"thoughtsTokenCount":0,"candidatesTokenCount":0,"promptTokenCount":0,"cachedContentTokenCount":0}`, 0, 0, 0, 0},
	} {
		state.ProcessChunk(`{"usageMetadata":` + tc.body + `}`)
		usage := state.buildMessageDeltaUsage()
		require.Equal(t, tc.input, usage["input_tokens"])
		require.Equal(t, tc.output, usage["output_tokens"])
		require.Equal(t, tc.total, state.usageInputTotal)
		if tc.cached > 0 {
			require.Equal(t, tc.cached, usage["cache_read_input_tokens"])
		} else {
			require.NotContains(t, usage, "cache_read_input_tokens")
			require.NotContains(t, usage, "output_tokens_details")
		}
	}
}

func TestGeminiUsage_NonStreamKeepsMissingAndZeroFields(t *testing.T) {
	for _, tc := range []struct {
		meta string
		want *types.Usage
	}{
		{"", nil},
		{`,"usageMetadata":{}`, &types.Usage{}},
		{`,"usageMetadata":{"cachedContentTokenCount":40,"thoughtsTokenCount":7}`, &types.Usage{CacheReadInputTokens: 40, OutputTokens: 7, OutputTokensDetails: &types.ClaudeOutputTokensDetails{ThinkingTokens: 7}}},
		{`,"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":40,"candidatesTokenCount":20,"thoughtsTokenCount":7}`, &types.Usage{InputTokens: 60, InputTotalTokens: 100, CacheReadInputTokens: 40, OutputTokens: 27, OutputTokensDetails: &types.ClaudeOutputTokensDetails{ThinkingTokens: 7}}},
	} {
		body := `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}]` + tc.meta + `}`
		response, err := (&GeminiProvider{}).ConvertToClaudeResponse(&types.ProviderResponse{Body: []byte(body)})
		require.NoError(t, err)
		require.Equal(t, tc.want, response.Usage)
	}
}

func TestNormalizeOpenAIUsageUnattributedCache(t *testing.T) {
	// cached 超过 prompt：缓存无法归属，三处落盘按原始输入记。
	usage := normalizeOpenAIUsage(nil, &openAIUsageDetails{PromptTokens: 100, PromptTokenDetails: openAITokenDetails{CachedTokens: 300}})
	require.False(t, usage.InputTotalTokens != 100 || usage.UnattributedCacheInput == nil || *usage.UnattributedCacheInput != 100, "usage = %+v", usage)
}
