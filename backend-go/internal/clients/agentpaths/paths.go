// Package agentpaths 解析后端所在机器的原生 Agent 数据目录，不接受浏览器传入路径。
package agentpaths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/clients/piroam"
)

func Root(agent string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("解析用户目录失败: %w", err)
	}
	var env, fallback string
	switch agent {
	case "claude":
		env, fallback = "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")
	case "codex":
		env, fallback = "CODEX_HOME", filepath.Join(home, ".codex")
	case "pi":
		return piagent.ResolveConfigDir()
	case "pi-roam":
		return piroam.SharedConfigDir()
	case "dsh":
		env, fallback = "DSH_HOME", filepath.Join(home, ".dsh")
	case "opencode":
		env, fallback = "XDG_DATA_HOME", filepath.Join(home, ".local", "share")
	default:
		return "", fmt.Errorf("不支持的客户端: %s", agent)
	}
	if value := strings.TrimSpace(os.Getenv(env)); value != "" {
		fallback = value
	}
	if agent == "opencode" {
		fallback = filepath.Join(fallback, "opencode")
	}
	return filepath.Abs(fallback)
}

// Within 以真实路径核验归属，防止数据目录内的链接指向任意本机文件。
func Within(root, path string) error {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(base, target)
	if err != nil || !filepath.IsLocal(relative) {
		return fmt.Errorf("路径不在已配置的数据目录内")
	}
	return nil
}

// OpenCodeConfig 让插件、MCP 与供应商配置指向同一份用户级文件。
func OpenCodeConfig() (string, error) {
	path := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG"))
	if path == "" {
		dir := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_DIR"))
		if dir == "" {
			base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
			if base == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return "", fmt.Errorf("解析 OpenCode 用户目录失败: %w", err)
				}
				base = filepath.Join(home, ".config")
			}
			dir = filepath.Join(base, "opencode")
		}
		path = filepath.Join(dir, "opencode.json")
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if _, err := os.Stat(path + "c"); !os.IsNotExist(err) {
				path += "c"
			}
		}
	}
	return filepath.Abs(path)
}
