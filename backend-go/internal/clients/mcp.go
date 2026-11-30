package clients

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/clients/piagent"
)

// ListClientMCP 只发现各客户端原生配置中的 MCP。
func ListClientMCP() gin.HandlerFunc {
	return listClientMCP([]mcpsync.Adapter{
		mcpsync.NewClaudeCodeAdapter(resolveClaudeCodeMCPPath),
		mcpsync.NewCodexAdapter(resolveCodexMCPPath),
		mcpsync.NewOpenCodeAdapter(resolveOpenCodeMCPPath, decodeOpenCodeMCPConfig),
		mcpsync.NewPiAdapter(resolvePiMCPPath),
		mcpsync.NewDSHAdapter(resolveDSHMCPPath),
	})
}

func listClientMCP(adapters []mcpsync.Adapter) gin.HandlerFunc {
	return func(c *gin.Context) {
		agents, detected := mcpsync.Discover(adapters...)
		c.Header("Cache-Control", "no-store")
		c.JSON(200, gin.H{"agents": agents, "detected": detected})
	}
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
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return absolutePath(filepath.Join(dir, "mcp.json")), nil
	}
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
