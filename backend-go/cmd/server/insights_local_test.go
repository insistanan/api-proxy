package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/history"
)

func TestLocalInsightSession_UsesSharedMessagesWithoutTreatingToolOutputAsInput(t *testing.T) {
	local := localInsightSession(history.Snapshot{Session: history.Session{Key: "native", ID: "id", Agent: "claude", Title: "修复", Updated: 1000}, Revision: "rev", Messages: []history.Message{
		{Role: "user", Time: 100, Blocks: []history.Block{{Kind: "text", Text: "修复"}}},
		{Role: "assistant", Model: "claude-sonnet", Blocks: []history.Block{{Kind: "tool_call", Name: "shell", CallID: "c", Text: "go test"}}},
		{Role: "user", Blocks: []history.Block{{Kind: "tool_result", CallID: "c", Text: "FAIL", Error: true}}},
		{Role: "assistant", Model: "gpt-5", Blocks: []history.Block{{Kind: "text", Text: "改用另一模型定位问题"}}},
	}})
	require.Equal(t, []string{"claude-sonnet", "gpt-5"}, local.Models)
	require.Len(t, local.Transcript.Turns, 1)
	turn := local.Transcript.Turns[0]
	require.Equal(t, "修复", turn.UserText)
	require.EqualValues(t, 100, turn.At)
	require.Equal(t, "tool", turn.Context[1].Role)
	require.Equal(t, "c", turn.Context[1].CallID)
	require.True(t, turn.Context[1].Error)
}
