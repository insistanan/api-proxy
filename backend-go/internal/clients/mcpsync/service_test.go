package mcpsync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/filetxn"
)

func TestSave_ConflictPreservesExternalEditAndContinuesDistribution(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(filepath.Join(dir, "servers.json"))
	claudePath := filepath.Join(dir, "claude.json")
	piPath := filepath.Join(dir, "pi.json")
	claude := NewClaudeCodeAdapter(func() (string, error) { return claudePath, nil })
	// 准备第二个客户端时，第一个客户端的旧版本已读入，但分发尚未开始。
	external := []byte(`{"theme":"local"}`)
	pi := NewPiAdapter(func() (string, error) {
		return piPath, os.WriteFile(claudePath, external, 0600)
	})
	service := NewService(store, claude, pi)
	servers := []Server{{Name: "demo", Transport: TransportStdio, Command: "demo", Agents: []AgentKey{AgentClaudeCode, AgentPi}}}
	result, err := service.Save(Revision(nil), servers)
	require.NoError(t, err, "列表已保存，单个客户端的冲突由逐项结果报告")
	require.Len(t, result.Agents, 2)
	failed, saved := result.Agents[0], result.Agents[1]
	require.Equal(t, AgentClaudeCode, failed.Key)
	require.False(t, failed.OK)
	require.False(t, failed.Committed)
	require.Contains(t, failed.Error, filetxn.ErrConflict.Error())
	require.Equal(t, AgentPi, saved.Key)
	require.True(t, saved.OK, saved.Error)
	current, err := os.ReadFile(claudePath)
	require.NoError(t, err)
	require.Equal(t, external, current)
	current, err = os.ReadFile(piPath)
	require.NoError(t, err)
	require.JSONEq(t, `{"mcpServers":{"demo":{"type":"stdio","command":"demo","enabled":true}}}`, string(current))

	stored, revision, err := service.Snapshot()
	require.NoError(t, err)
	require.Equal(t, servers, stored)
	require.NotEmpty(t, revision)
	require.Equal(t, result.Revision, revision)
	_, err = service.Save(Revision(nil), servers)
	require.ErrorIs(t, err, ErrRevisionConflict)

	// 重新打开后，未提交的客户端仍能从原状态补发，并保留外部新增的非托管字段。
	reopened := NewService(store, claude, NewPiAdapter(func() (string, error) { return piPath, nil }))
	retried, err := reopened.Save(revision, servers)
	require.NoError(t, err)
	require.Len(t, retried.Agents, 2)
	for _, agent := range retried.Agents {
		require.True(t, agent.OK, agent.Error)
	}
	current, err = os.ReadFile(claudePath)
	require.NoError(t, err)
	require.JSONEq(t, `{"theme":"local","mcpServers":{"demo":{"type":"stdio","command":"demo"}}}`, string(current))
}
