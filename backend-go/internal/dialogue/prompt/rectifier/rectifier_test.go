package rectifier

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRectifyThinkingBudget_OnlyRejectedConstraint(t *testing.T) {
	const minimum = `{"error":{"message":"thinking.budget_tokens: Input should be greater than or equal to 1024"}}`
	const maximum = `{"error":{"message":"max_tokens must be greater than budget_tokens"}}`
	for _, tc := range []struct {
		mode, budget, limit, rejection, want string
	}{
		{"enabled", "500", "8192", minimum, "1024"},
		{"enabled", "512", "1025", `{"error":{"message":"budget_tokens must be >= 1024 for thinking"}}`, "1024"},
		{"enabled", "8192", "8192", maximum, "8191"},
		{"enabled", "8193", "8192", maximum, "8191"},
		{"enabled", "500", "1024", minimum, ""},
		{"enabled", "500", "1000", minimum, ""},
		{"enabled", "4096", "8192", minimum, ""},
		{"enabled", "500", "8192", maximum, ""},
		{"adaptive", "500", "8192", minimum, ""},
		{"disabled", "500", "8192", minimum, ""},
		{"enabled", "500", "8192", `{"error":{"message":"rate limit exceeded"},"request":"budget_tokens >= 1024"}`, ""},
		{"enabled", "500", "8192", `{"error":{"message":"budget_tokens must be >= 10240"}}`, ""},
		{"enabled", "500", "8192", "", ""},
	} {
		body := fmt.Sprintf(`{"thinking":{"type":"%s","budget_tokens":%s},"max_tokens":%s,"id":9007199254740993}`, tc.mode, tc.budget, tc.limit)
		out, applied, err := RectifyThinkingBudget([]byte(body), []byte(tc.rejection))
		require.NoError(t, err)
		require.Equal(t, tc.want != "", applied, body)
		if !applied {
			require.Equal(t, body, string(out))
			continue
		}
		require.Equal(t, tc.want, gjson.GetBytes(out, "thinking.budget_tokens").Raw)
		require.Equal(t, tc.limit, gjson.GetBytes(out, "max_tokens").Raw)
		require.Equal(t, "9007199254740993", gjson.GetBytes(out, "id").Raw)
	}
	for _, body := range []string{`{}`, `{"thinking":{"type":"enabled"},"max_tokens":8192}`, `{"thinking":{"type":"enabled","budget_tokens":512}}`} {
		out, applied, err := RectifyThinkingBudget([]byte(body), []byte(minimum))
		require.NoError(t, err)
		require.False(t, applied)
		require.Equal(t, body, string(out))
	}
	for _, body := range []string{
		`{"thinking":{"type":"enabled","budget_tokens":500.5},"max_tokens":8192}`,
		`{"thinking":{"type":"enabled","budget_tokens":500},"max_tokens":9223372036854775808}`,
		`{"thinking":{"type":"enabled","budget_tokens":500},"max_tokens":1000.5}`,
		`{"thinking":{"type":"enabled","budget_tokens":500},"max_tokens":"1000"}`,
	} {
		out, applied, err := RectifyThinkingBudget([]byte(body), []byte(minimum))
		require.Error(t, err)
		require.False(t, applied)
		require.Equal(t, body, string(out))
	}
}

func TestRectifyThinkingSignature_OnlyLocatedHistory(t *testing.T) {
	const invalid = `messages.0.content.0: Invalid 'signature' in 'thinking' block`
	const history = `{"role":"assistant","content":[{"type":"thinking","thinking":"first","signature":"bad"},{"type":"redacted_thinking","data":"opaque"},{"type":"text","text":"hello","signature":"stray"}]}`
	const next = `{"role":"user","content":"next"}`
	const call = `{"role":"assistant","content":[{"type":"thinking","thinking":"current","signature":"keep"},{"type":"text","text":"ok"},{"type":"tool_use","id":"a"}]}`
	const result = `{"role":"user","content":[{"type":"tool_result","tool_use_id":"a"}]}`
	const full = history + "," + next + "," + call + "," + result
	for _, tc := range []struct{ messages, message, removed string }{
		{full, invalid, "bad"},
		{full, "messages.0.content.2.signature: Extra inputs are not permitted", "stray"},
		{full, "messages.0.content.1.signature: Field required", ""},
		{full, "messages.8.content.0: Invalid 'signature' in 'thinking' block", ""},
		{full, "Invalid 'signature' in 'thinking' block", ""},
		{full, "Unable to submit request because Thought signature is not valid", ""},
		{full, "assistant message must start with a thinking block", ""},
		{full, "Expected `thinking` or `redacted_thinking`, but found `tool_use`", ""},
		{full, "signature: Field required", ""},
		{full, "content.0.signature: Extra inputs are not permitted", ""},
		{full, "thinking or redacted_thinking blocks cannot be modified", ""},
		{full, "invalid model name", ""},
		{history, invalid, ""},
		{history + "," + result, invalid, ""},
		{call + "," + result + "," + next, invalid, ""},
		{`{"role":"assistant","content":[{"type":"thinking","thinking":"only"}]},` + next, invalid, ""},
	} {
		body := `{"thinking":{"type":"enabled"},"messages":[` + tc.messages + `]}`
		rejection := fmt.Sprintf(`{"error":{"message":%q}}`, tc.message)
		out, applied, err := RectifyThinkingSignature([]byte(body), []byte(rejection), []byte(body))
		require.NoError(t, err)
		require.Equal(t, tc.removed != "", applied, tc.message)
		if !applied {
			require.Equal(t, body, string(out))
			continue
		}
		require.NotContains(t, string(out), tc.removed)
		require.Contains(t, string(out), call)
		require.Contains(t, string(out), `"data":"opaque"`)
		require.Contains(t, string(out), `"thinking":{"type":"enabled"}`)
		if tc.removed == "stray" {
			require.Contains(t, string(out), `"signature":"bad"`)
		} else {
			require.Contains(t, string(out), `"signature":"stray"`)
		}
	}
}
