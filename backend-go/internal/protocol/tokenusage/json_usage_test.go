package tokenusage

import "testing"

func TestExtractGeminiUsage(t *testing.T) {
	usage := ExtractGeminiUsage([]byte(`{"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":600,"candidatesTokenCount":20,"thoughtsTokenCount":5}}`))
	if usage == nil || usage.InputTokens != 400 || usage.InputTotalTokens != 1000 || usage.CacheReadInputTokens != 600 ||
		usage.OutputTokens != 25 || usage.UnattributedCacheInput != nil {
		t.Fatalf("usage = %+v", usage)
	}
	if usage := ExtractGeminiUsage([]byte(`{"candidates":[]}`)); usage != nil {
		t.Fatalf("缺少 usageMetadata 应返回 nil: %+v", usage)
	}
}
