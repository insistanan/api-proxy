package logger

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const thinkingSSE = `event: message_start
data: {"type":"message_start","message":{"model":"actual","content":[]}}

data:{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"甲","signature":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"乙🌱"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"part1"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"part2"}}

data: {"type":"content_block_stop","index":0}

data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool-a"}}

data: {"type":"content_block_stop","index":1}

data: {"type":"message_stop"}

`

func TestAnalyzeThinking_StreamAndIncompleteLogs(t *testing.T) {
	ctx := context.Background()
	entry := TrafficLog{Phase: PhaseUpstreamResponse, Body: thinkingSSE, Stream: true}
	s := analyzeThinking(ctx, entry)
	require.NotNil(t, s)
	require.Equal(t, "actual", s.Model)
	require.Equal(t, 1, s.Blocks)
	require.Equal(t, 3, s.Characters)
	require.Equal(t, 1, s.Signed)
	require.Zero(t, s.EmptySignature)
	require.Equal(t, 1, s.ToolCalls)
	encoded, err := json.Marshal(s)
	require.NoError(t, err)
	for _, value := range []string{"乙", "part1", "tool-a"} {
		require.NotContains(t, string(encoded), value)
	}
	for _, body := range []string{strings.Split(thinkingSSE, "data: {\"type\":\"message_stop")[0], strings.Replace(thinkingSSE, "thinking_delta", `invalid"`, 1), `{"error":{"message":"bad"}}`} {
		entry.Body = body
		require.Nil(t, analyzeThinking(ctx, entry))
	}
	entry.Body = `{"content":[{"type":"thinking","thinking":"hello"},{"type":"redacted_thinking","data":"opaque"}]}`
	s = analyzeThinking(ctx, entry)
	require.NotNil(t, s)
	require.Equal(t, 1, s.Redacted)
	require.Equal(t, 5, s.Characters)
	require.Zero(t, s.Signed)
	entry.Truncated = true
	require.Nil(t, analyzeThinking(ctx, entry))
	entry = TrafficLog{Phase: PhaseClientInput, BodyState: "summary", Body: `{"messages":[]}`}
	require.Nil(t, analyzeThinking(ctx, entry))
}

func TestThinkingDetail_MatchesPreviousToolByID(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	const body = `{"model":"alias","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tool-a"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-a"}]}]}`
	const sent = `{"model":"actual","thinking":{"type":"enabled","clear_thinking":false},"max_tokens":8192,"reasoning_effort":"low","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"hi","signature":""}]}]}`
	now := time.Now().UnixMilli()
	for i, entry := range []TrafficLog{
		{RequestID: "first", Phase: PhaseClientRequest, Body: `{"messages":[]}`},
		{RequestID: "first", Phase: PhaseUpstreamResponse, Body: thinkingSSE, StatusCode: 200, Stream: true},
		{RequestID: "first", Phase: PhaseRequestEnd, Body: `{"status":"completed","conversationId":"c"}`},
		{RequestID: "second", Phase: PhaseClientRequest, Body: body},
		{RequestID: "second", Phase: PhaseUpstreamRequest, AttemptID: "a", Body: sent},
		{RequestID: "second", Phase: PhaseRequestEnd, Body: `{"status":"completed","conversationId":"c"}`},
	} {
		entry.APIType, entry.UnixMilli = "Messages", now+int64(i)
		require.NoError(t, store.RecordTraffic(entry))
	}
	require.NoError(t, store.Flush())
	ctx := context.Background()
	detail, err := store.GetSystemLogDetail(ctx, "second")
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Len(t, detail.TrafficLogs, 3)
	input, upstream := detail.TrafficLogs[0].Thinking, detail.TrafficLogs[1].Thinking
	require.NotNil(t, input)
	require.True(t, input.MissingHistory)
	require.Zero(t, input.Blocks)
	require.NotNil(t, upstream)
	require.Equal(t, 1, upstream.EmptySignature)
	require.Equal(t, "low", upstream.ReasoningEffort)
	require.Equal(t, "8192", upstream.MaxTokens)
	require.NotNil(t, upstream.ClearThinking)
	require.False(t, *upstream.ClearThinking)
	for _, changed := range []string{
		strings.ReplaceAll(body, "tool-a", "another"),
		strings.Replace(body, "tool-a", "another", 1),
		strings.Replace(body, `{"type":"tool_use"`, `{"type":"thinking","thinking":"saved"},{"type":"tool_use"`, 1),
	} {
		entries := []TrafficLog{{Phase: PhaseClientRequest, Body: changed}}
		require.NoError(t, store.attachThinking(ctx, entries, &ContextChange{PreviousRequestID: "first"}))
		require.False(t, entries[0].Thinking.MissingHistory)
	}
}
