package clients

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/clients/piagent"
)

// NewMCPService 装配客户端原生路径与适配器；仅显式操作会分发配置。
func NewMCPService(listPath string) *mcpsync.Service {
	return mcpsync.NewService(mcpsync.NewStore(listPath), clientMCPAdapters()...)
}

func clientMCPAdapters() []mcpsync.Adapter {
	return []mcpsync.Adapter{
		mcpsync.NewClaudeCodeAdapter(resolveClaudeCodeMCPPath),
		mcpsync.NewCodexAdapter(resolveCodexMCPPath),
		mcpsync.NewOpenCodeAdapter(resolveOpenCodeMCPPath, decodeOpenCodeMCPConfig),
		mcpsync.NewPiAdapter(resolvePiMCPPath),
		mcpsync.NewDSHAdapter(resolveDSHMCPPath),
	}
}

// DiscoverClientMCP 只读取原生配置，不写入统一列表或客户端文件。
func DiscoverClientMCP() ([]mcpsync.AgentStatus, []mcpsync.DetectedServer) {
	return mcpsync.Discover(clientMCPAdapters()...)
}

// resolveClaudeCodeMCPPath 返回 Claude Code 用户级配置 .claude.json 的路径。
// MCP 条目位于该文件的 mcpServers 中，settings.json 不承载 MCP。CLAUDE_CONFIG_DIR 生效方式以第三方资料为准，待实机确认。
func resolveClaudeCodeMCPPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return absolutePath(filepath.Join(dir, ".claude.json")), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("解析用户目录失败: %w", err)
	}
	return filepath.Join(home, ".claude.json"), nil
}

// resolveCodexMCPPath 复用 Codex 的路径解析（CODEX_HOME 或 ~/.codex）。
func resolveCodexMCPPath() (string, error) {
	configPath, _, _, err := resolveCodexPaths()
	return configPath, err
}

// resolveOpenCodeMCPPath 复用 OpenCode 配置路径解析。
func resolveOpenCodeMCPPath() (string, error) {
	return resolveOpenCodeConfigPath(), nil
}

func resolvePiMCPPath() (string, error) {
	dir, err := piagent.ResolveConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mcp.json"), nil
}

func resolveDSHMCPPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("DSH_HOME")); dir != "" {
		return absolutePath(filepath.Join(dir, "cordis.patch.yml")), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("解析 DSH 用户目录失败: %w", err)
	}
	return filepath.Join(home, ".dsh", "cordis.patch.yml"), nil
}

// decodeOpenCodeMCPConfig 解析 OpenCode 的 JSON/JSONC 配置，去注释规则与 opencode.go 一致。
func decodeOpenCodeMCPConfig(raw []byte) (map[string]any, error) {
	cleaned, err := normalizeJSONC(raw)
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(cleaned, &root); err != nil {
		return nil, fmt.Errorf("JSON/JSONC 格式无效: %w", err)
	}
	if root == nil {
		return nil, fmt.Errorf("顶层必须是 JSON 对象")
	}
	return root, nil
}
