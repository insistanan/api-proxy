package tokenusage

import (
	"github.com/stretchr/testify/require"
)

import "testing"

func TestExtractGeminiUsage(t *testing.T) {
	usage := ExtractGeminiUsage([]byte(`{"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":600,"candidatesTokenCount":20,"thoughtsTokenCount":5}}`))
	require.False(t, usage == nil || usage.InputTokens != 400 || usage.InputTotalTokens != 1000 || usage.CacheReadInputTokens != 600 ||
		usage.OutputTokens != 25 || usage.UnattributedCacheInput != nil, "usage = %+v", usage)
	require.Nil(t, ExtractGeminiUsage([]byte(`{"candidates":[]}`)), "缺少 usageMetadata 应返回 nil")
}
