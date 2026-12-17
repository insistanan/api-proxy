package clients

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

func TestApplyAgentPromptToAll_PreservesPerTargetCommittedState(t *testing.T) {
	baseDir := t.TempDir()
	origSpecs := make(map[string]agentPromptSpec, len(agentPromptSpecs))
	for key, spec := range agentPromptSpecs {
		origSpecs[key] = spec
	}
	t.Cleanup(func() {
		for key, spec := range origSpecs {
			agentPromptSpecs[key] = spec
		}
	})

	agentPromptSpecs["claude-code"] = agentPromptSpec{
		displayName: "Claude Code",
		resolvePath: func() (string, error) { return "", errors.New("未配置主目录") },
	}
	agentPromptSpecs["codex"] = agentPromptSpec{
		displayName: "Codex",
		resolvePath: func() (string, error) { return filepath.Join(baseDir, "codex.md"), nil },
	}
	agentPromptSpecs["opencode"] = agentPromptSpec{
		displayName: "OpenCode",
		resolvePath: func() (string, error) { return filepath.Join(baseDir, "opencode.md"), nil },
	}
	agentPromptSpecs["pi"] = agentPromptSpec{
		displayName: "pi",
		resolvePath: func() (string, error) { return filepath.Join(baseDir, "pi.md"), nil },
	}
	agentPromptSpecs["dsh"] = agentPromptSpec{
		displayName: "DSH",
		resolvePath: func() (string, error) { return filepath.Join(baseDir, "dsh.md"), nil },
	}
	agentPromptSpecs["antigravity"] = agentPromptSpec{
		displayName: "Antigravity CLI",
		resolvePath: func() (string, error) { return filepath.Join(baseDir, "antigravity.md"), nil },
	}

	writer := func(path string, _ []byte) error {
		switch filepath.Base(path) {
		case "codex.md":
			return filetxn.ErrConflict
		case "opencode.md":
			return &atomicfile.CommittedError{Phase: "sync_dir", Err: errors.New("fsync dir failed")}
		default:
			return nil
		}
	}

	res, err := applyAgentPromptToAll("shared prompt", writer)
	require.NoError(t, err)
	require.False(t, res.Success)
	require.Len(t, res.Results, len(agentPromptApplyOrder))

	byAgent := make(map[string]AgentPromptApplyResult, len(res.Results))
	for _, item := range res.Results {
		byAgent[item.Agent] = item
	}

	require.False(t, byAgent["claude-code"].Success)
	require.False(t, byAgent["claude-code"].Committed)
	require.Contains(t, byAgent["claude-code"].Error, "解析提示词文件路径失败")

	require.False(t, byAgent["codex"].Success)
	require.False(t, byAgent["codex"].Committed)
	require.NotEmpty(t, byAgent["codex"].Error)

	require.False(t, byAgent["opencode"].Success)
	require.True(t, byAgent["opencode"].Committed, "替换后收尾失败必须保留 committed=true")
	require.Contains(t, byAgent["opencode"].Error, "fsync dir failed")

	require.True(t, byAgent["pi"].Success)
	require.False(t, byAgent["pi"].Committed)
	require.Empty(t, byAgent["pi"].Error)
}
