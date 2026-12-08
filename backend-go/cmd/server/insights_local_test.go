package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/insights"
)

func TestReadLocal_OversizedSessionIsSkippedWithoutSyncError(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_DATA_HOME", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "DSH_HOME"} {
		t.Setenv(name, filepath.Join(root, name))
	}
	projects := filepath.Join(root, "CLAUDE_CONFIG_DIR", "projects")
	require.NoError(t, os.MkdirAll(projects, 0700))
	old := time.Now().Add(-4 * time.Hour)
	for _, id := range []string{"normal", "oversized"} {
		path := filepath.Join(projects, id+".jsonl")
		require.NoError(t, os.WriteFile(path, []byte("{\"type\":\"user\",\"message\":{\"content\":\"正常输入\"}}\n"), 0600))
		if id == "oversized" {
			require.NoError(t, os.Truncate(path, (64<<20)+1))
		}
		require.NoError(t, os.Chtimes(path, old, old))
	}
	source := insightsLogSource{history: history.New()}
	for range 2 {
		var visited []string
		err := source.ReadLocal(context.Background(), map[string]string{}, func(local insights.LocalSession) error {
			require.False(t, local.Deferred)
			visited = append(visited, local.ID)
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, []string{"normal"}, visited)
	}
}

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
