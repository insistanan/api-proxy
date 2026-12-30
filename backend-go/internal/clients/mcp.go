package clients

import (
	"path/filepath"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/clients/piroam"
)

// NewMCPService 装配客户端原生路径与适配器；仅显式操作会分发配置。
func NewMCPService(listPath string) *mcpsync.Service {
	return mcpsync.NewService(mcpsync.NewStore(listPath), clientMCPAdapters()...)
}

func clientMCPAdapters() []mcpsync.Adapter {
	return []mcpsync.Adapter{
		mcpsync.NewClaudeCodeAdapter(resolveClaudeCodeUserConfigPath),
		mcpsync.NewCodexAdapter(resolveCodexMCPPath),
		mcpsync.NewOpenCodeAdapter(resolveOpenCodeMCPPath, decodeOpenCodeMCPConfig),
		mcpsync.NewPiAdapter(resolvePiMCPPath),
		mcpsync.NewPiRoamAdapter(resolvePiRoamMCPPath),
		mcpsync.NewDSHAdapter(resolveDSHMCPPath),
	}
}

// resolveCodexMCPPath 复用 Codex 的路径解析（CODEX_HOME 或 ~/.codex）。
func resolveCodexMCPPath() (string, error) {
	configPath, _, _, err := resolveCodexPaths()
	return configPath, err
}

// resolveOpenCodeMCPPath 复用 OpenCode 配置路径解析。
func resolveOpenCodeMCPPath() (string, error) {
	return agentpaths.OpenCodeConfig()
}

func resolvePiMCPPath() (string, error) {
	dir, err := piagent.ResolveConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mcp.json"), nil
}

func resolvePiRoamMCPPath() (string, error) {
	return piroam.SharedMCPPath()
}

func resolveDSHMCPPath() (string, error) {
	dir, err := agentpaths.Root("dsh")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cordis.patch.yml"), nil
}

func decodeOpenCodeMCPConfig(raw []byte) (map[string]any, error) {
	return decodeClientJSONC(raw, "顶层必须是 JSON 对象")
}
