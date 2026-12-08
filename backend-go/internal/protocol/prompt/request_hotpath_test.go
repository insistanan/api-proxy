package prompt

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPromptCachePreservesRawHistoryAndBudget(t *testing.T) {
	history := `{"role":"assistant","content":[{"type":"thinking","thinking":"signed","signature":"sig"}],"unknown":9007199254740993}`
	body := []byte(`{"system":"说明","tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"first"},` + history + `,{"role":"user","content":"last"},{"role":"assistant","content":[{"type":"text","text":"reply"},{"type":"thinking","signature":"tail"}]}],"extra":1.2300e+40}`)
	got, modified, stats := InjectPromptCacheBreakpoints(body)
	require.True(t, modified)
	require.Equal(t, 4, stats.InjectedCount)
	require.Contains(t, string(got), history)
	require.Equal(t, "1.2300e+40", gjson.GetBytes(got, "extra").Raw)
	require.False(t, gjson.GetBytes(got, "messages.3.content.1.cache_control").Exists())
	require.True(t, gjson.GetBytes(got, "messages.3.content.0.cache_control").Exists())
	again, modified, stats := InjectPromptCacheBreakpoints(got)
	require.False(t, modified)
	require.Equal(t, 4, stats.ExistingCount)
	require.Equal(t, got, again)
}

func TestPromptEscapedToolResultAndClassification(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"tool_\u0072esult","tool_use_id":"call","content":"done"},{"type":"text","text":"continue"}]}]}`)
	classification := ClassifyRequest(body, true, true, true)
	require.Equal(t, "agent", classification.Initiator)
	require.False(t, classification.IsWarmup)
	got, modified := MergeToolResults(body)
	require.True(t, modified)
	require.Equal(t, "done\n\ncontinue", gjson.GetBytes(got, "messages.0.content.0.content").Str)

	plain := []byte(`{"messages":[{"role":"user","content":"hello"}],"n":9007199254740993}`)
	got, modified = MergeToolResults(plain)
	require.False(t, modified)
	require.True(t, bytes.Equal(plain, got))
	require.Equal(t, CopilotClassification{Initiator: "user", IsWarmup: true}, ClassifyRequest(plain, true, true, true))
}

func BenchmarkPromptRequestHotPath(b *testing.B) {
	body := []byte(`{"system":"instruction","tools":[{"name":"read","input_schema":{"type":"object"}}],"messages":[` +
		strings.Repeat(`{"role":"assistant","content":[{"type":"text","text":"`+strings.Repeat("history ", 512)+`"}]},`, 128) +
		`{"role":"user","content":"continue"}]}`)
	for _, name := range []string{"cache", "classify", "merge-noop"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				switch name {
				case "cache":
					InjectPromptCacheBreakpoints(body)
				case "classify":
					ClassifyRequest(body, true, true, true)
				default:
					MergeToolResults(body)
				}
			}
		})
	}
}
