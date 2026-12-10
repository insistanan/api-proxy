package rectifier

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldRectifyThinkingBudget(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		expected bool
	}{
		{
			name:     "1024 constraint error",
			body:     `{"error":{"type":"invalid_request_error","message":"thinking.budget_tokens: Input should be greater than or equal to 1024"}}`,
			expected: true,
		},
		{
			name:     "1024 constraint error with >= 1024",
			body:     `{"error":{"message":"budget_tokens must be >= 1024 for thinking"}}`,
			expected: true,
		},
		{
			name:     "max_tokens must be greater than budget_tokens",
			body:     `{"error":{"message":"max_tokens must be greater than budget_tokens"}}`,
			expected: true,
		},
		{
			name:     "unrelated error",
			body:     `{"error":{"message":"rate limit exceeded"}}`,
			expected: false,
		},
		{
			name:     "empty body",
			body:     ``,
			expected: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ShouldRectifyThinkingBudget([]byte(tc.body))
			assert.False(t, got != tc.expected, "ShouldRectifyThinkingBudget() = %v, want %v", got, tc.expected)
		})
	}
}

func TestRectifyThinkingBudget(t *testing.T) {
	t.Run("normal rectification", func(t *testing.T) {
		input := `{"model":"claude-3-7-sonnet-20250219","thinking":{"type":"enabled","budget_tokens":500},"max_tokens":1000}`
		rectified, applied, stats, err := RectifyThinkingBudget([]byte(input))
		require.NoError(t, err)
		require.True(t, applied, "expected applied = true")
		assert.False(t, stats.PreviousBudgetTokens != 500 || stats.NewBudgetTokens != DefaultThinkingBudgetTokens, "unexpected budget tokens stats: %+v", stats)
		assert.False(t, stats.NewMaxTokens != DefaultMaxTokensForBudget, "unexpected max tokens stats: %+v", stats)

		var payload map[string]interface{}
		require.NoError(t, json.Unmarshal(rectified, &payload), "unmarshal rectified failed")
		thinking := payload["thinking"].(map[string]interface{})
		if thinking["budget_tokens"].(float64) != DefaultThinkingBudgetTokens {
			t.Errorf("budget_tokens = %v, want %v", thinking["budget_tokens"], DefaultThinkingBudgetTokens)
		}
		if payload["max_tokens"].(float64) != DefaultMaxTokensForBudget {
			t.Errorf("max_tokens = %v, want %v", payload["max_tokens"], DefaultMaxTokensForBudget)
		}
	})

	t.Run("invalid budget_tokens still rectifies", func(t *testing.T) {
		input := `{"thinking":{"type":"enabled","budget_tokens":500.5},"max_tokens":1000}`
		rectified, applied, stats, err := RectifyThinkingBudget([]byte(input))
		require.False(t, err != nil || !applied, "非法 budget_tokens 应继续整流：applied=%v, err=%v", applied, err)
		assert.False(t, stats.PreviousBudgetTokens != 0 || stats.PreviousMaxTokens != 1000, "unexpected stats: %+v", stats)
		var payload map[string]interface{}
		require.NoError(t, json.Unmarshal(rectified, &payload), "unmarshal rectified failed")
		if got := payload["thinking"].(map[string]interface{})["budget_tokens"]; got != float64(DefaultThinkingBudgetTokens) {
			t.Errorf("budget_tokens = %v, want %v", got, DefaultThinkingBudgetTokens)
		}
	})

	t.Run("adaptive thinking skips rectification", func(t *testing.T) {
		input := `{"model":"claude-3-7-sonnet-20250219","thinking":{"type":"adaptive"},"max_tokens":4000}`
		_, applied, _, err := RectifyThinkingBudget([]byte(input))
		require.False(t, applied || err != nil, "adaptive thinking 应跳过整流：applied=%v, err=%v", applied, err)
	})

	for _, input := range []string{
		`{"thinking":{"type":"enabled","budget_tokens":500},"max_tokens":9223372036854775808}`,
		`{"thinking":{"type":"enabled","budget_tokens":500},"max_tokens":1000.5}`,
		`{"thinking":{"type":"enabled","budget_tokens":500},"max_tokens":"1000"}`,
	} {
		t.Run(input, func(t *testing.T) {
			rectified, applied, _, err := RectifyThinkingBudget([]byte(input))
			require.False(t, err == nil || applied || string(rectified) != input, "非法 max_tokens 应报错并保留原请求：applied=%v, body=%s, err=%v", applied, rectified, err)
		})
	}
}

func TestShouldRectifyThinkingSignature(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		expected bool
	}{
		{
			name:     "invalid signature in thinking block",
			body:     `{"error":{"message":"Invalid 'signature' in 'thinking' block"}}`,
			expected: true,
		},
		{
			name:     "thought signature not valid",
			body:     `{"error":{"message":"Unable to submit request because Thought signature is not valid"}}`,
			expected: true,
		},
		{
			name:     "must start with a thinking block",
			body:     `{"error":{"message":"assistant message must start with a thinking block"}}`,
			expected: true,
		},
		{
			name:     "expected thinking found tool_use",
			body:     "{\"error\":{\"message\":\"Expected `thinking` or `redacted_thinking`, but found `tool_use`\"}}",
			expected: true,
		},
		{
			name:     "signature field required",
			body:     `{"error":{"message":"signature: Field required"}}`,
			expected: true,
		},
		{
			name:     "signature extra inputs not permitted",
			body:     `{"error":{"message":"content.0.signature: Extra inputs are not permitted"}}`,
			expected: true,
		},
		{
			name:     "cannot be modified",
			body:     `{"error":{"message":"thinking or redacted_thinking blocks cannot be modified"}}`,
			expected: true,
		},
		{
			name:     "unrelated 400",
			body:     `{"error":{"message":"invalid model name"}}`,
			expected: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ShouldRectifyThinkingSignature([]byte(tc.body))
			assert.False(t, got != tc.expected, "ShouldRectifyThinkingSignature() = %v, want %v", got, tc.expected)
		})
	}
}

func TestRectifyThinkingSignature(t *testing.T) {
	t.Run("removes thinking and extra signature", func(t *testing.T) {
		input := `{
			"model": "claude-3-7-sonnet-20250219",
			"messages": [
				{
					"role": "assistant",
					"content": [
						{"type": "thinking", "thinking": "some thinking text", "signature": "sig123"},
						{"type": "redacted_thinking", "data": "abc"},
						{"type": "text", "text": "hello", "signature": "stray_sig"}
					]
				}
			]
		}`

		rectified, applied, stats := RectifyThinkingSignature([]byte(input))
		require.True(t, applied, "expected applied = true")
		assert.False(t, stats.RemovedThinkingBlocks != 1, "RemovedThinkingBlocks = %d, want 1", stats.RemovedThinkingBlocks)
		assert.False(t, stats.RemovedRedactedThinkingBlocks != 1, "RemovedRedactedThinkingBlocks = %d, want 1", stats.RemovedRedactedThinkingBlocks)
		assert.False(t, stats.RemovedSignatureFields != 1, "RemovedSignatureFields = %d, want 1", stats.RemovedSignatureFields)

		assert.False(t, strings.Contains(string(rectified), "stray_sig"), "expected stray_sig to be removed")
		assert.False(t, strings.Contains(string(rectified), "some thinking text"), "expected thinking block to be removed")
	})

	t.Run("removes top level thinking if tool_use turn lacks thinking block", func(t *testing.T) {
		input := `{
			"model": "claude-3-7-sonnet-20250219",
			"thinking": {"type": "enabled", "budget_tokens": 4000},
			"messages": [
				{
					"role": "assistant",
					"content": [
						{"type": "tool_use", "id": "call_1", "name": "test_tool", "input": {}}
					]
				}
			]
		}`

		rectified, applied, stats := RectifyThinkingSignature([]byte(input))
		require.True(t, applied, "expected applied = true")
		assert.False(t, !stats.RemovedTopLevelThinking, "expected RemovedTopLevelThinking = true")
		assert.False(t, strings.Contains(string(rectified), `"thinking"`), "expected top level thinking to be removed")
	})
}
