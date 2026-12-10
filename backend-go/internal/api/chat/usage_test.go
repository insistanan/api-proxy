package chat

import "github.com/stretchr/testify/require"

import "testing"

func TestExtractChatUsageInputTotal(t *testing.T) {
	tests := []struct {
		name             string
		body             string
		wantInput        int
		wantTotal        int
		wantUnattributed bool
	}{
		{name: "无缓存不保存总量", body: `{"usage":{"prompt_tokens":1000}}`, wantInput: 1000},
		{name: "缓存属于输入子集", body: `{"usage":{"prompt_tokens":1000,"prompt_tokens_details":{"cached_tokens":600}}}`, wantInput: 400, wantTotal: 1000},
		{name: "缓存超过输入", body: `{"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":300}}}`, wantInput: 0, wantTotal: 100, wantUnattributed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := extractChatUsage([]byte(tt.body))
			require.Falsef(t, usage.InputTokens != tt.wantInput || usage.InputTotalTokens != tt.wantTotal || (usage.UnattributedCacheInput != nil) != tt.wantUnattributed, "usage = %+v, want input=%d total=%d unattributed=%v", usage, tt.wantInput, tt.wantTotal, tt.wantUnattributed)
		})
	}
}

func TestMergeChatUsageInputTotal(t *testing.T) {
	current := extractChatUsage([]byte(`{"usage":{"prompt_tokens":1000,"prompt_tokens_details":{"cached_tokens":600}}}`))

	// 只带输出的尾包不改动输入总量。
	merged := mergeChatUsage(current, extractChatUsage([]byte(`{"usage":{"completion_tokens":20}}`)))
	require.False(t, merged.InputTotalTokens != 1000 || merged.OutputTokens != 20, "尾包覆盖了总量: %+v", merged)

	// prompt=0、cached>0 的后续 chunk：缓存无法归属，总量随缓存明细一起覆盖为 0。
	merged = mergeChatUsage(merged, extractChatUsage([]byte(`{"usage":{"prompt_tokens":0,"prompt_tokens_details":{"cached_tokens":300}}}`)))
	require.False(t, merged.InputTotalTokens != 0 || merged.CacheReadInputTokens != 300 || merged.UnattributedCacheInput == nil || *merged.UnattributedCacheInput != 0, "缓存无法归属时总量应归 0: %+v", merged)
}
