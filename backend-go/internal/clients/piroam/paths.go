// Package piroam 管理 Pi Roam 多实例的 models.json 配置（JSONC）以及共享配置路径。
// 不读写 Pi Roam 自身的 Secrets、数据目录、会话或默认模型偏好。
package piroam

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

const DefaultInstance = "default"

var instancePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

// ValidInstance 判断实例名是否合法（仅小写字母、数字、下划线和连字符）。
func ValidInstance(name string) bool {
	return instancePattern.MatchString(name)
}

// SharedConfigDir 返回 Pi 系列共享配置根目录 ~/.config/pi。
// Pi Roam 的共享 agents/mcp/skills 始终位于此处，不受 XDG_CONFIG_HOME 影响。
func SharedConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法解析用户主目录: %w", err)
	}
	return filepath.Join(home, ".config", "pi"), nil
}

// SharedAgentsPath 返回共享 AGENTS.md 路径。
func SharedAgentsPath() (string, error) {
	dir, err := SharedConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "AGENTS.md"), nil
}

// SharedMCPPath 返回共享 mcp.json 路径。
func SharedMCPPath() (string, error) {
	dir, err := SharedConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mcp.json"), nil
}

// SharedSkillsDir 返回共享 skills 目录路径。
func SharedSkillsDir() (string, error) {
	dir, err := SharedConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills"), nil
}

// ServerRoot 返回 Pi Roam 实例配置根目录。
// Linux 实例目录位于 $XDG_CONFIG_HOME/pi/server；其他平台位于 ~/.config/pi/server。
func ServerRoot() (string, error) {
	if runtime.GOOS == "linux" {
		if configured := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); configured != "" {
			abs, err := filepath.Abs(configured)
			if err != nil {
				return "", fmt.Errorf("解析 XDG_CONFIG_HOME 失败: %w", err)
			}
			return filepath.Join(abs, "pi", "server"), nil
		}
	}
	shared, err := SharedConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(shared, "server"), nil
}

// InstanceDir 返回指定实例的配置目录，非法实例名直接拒绝。
func InstanceDir(name string) (string, error) {
	if !ValidInstance(name) {
		return "", fmt.Errorf("实例名无效（仅允许小写字母、数字、下划线和连字符）: %q", name)
	}
	root, err := ServerRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, name)
	if filepath.Dir(dir) != root {
		return "", fmt.Errorf("实例路径无效: %q", name)
	}
	return dir, nil
}

// Instances 扫描配置目录得到实例列表；目录不存在或为空时仍返回默认实例 default。
func Instances() ([]string, error) {
	root, err := ServerRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{DefaultInstance}, nil
		}
		return nil, fmt.Errorf("读取 Pi Roam 实例目录失败: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsDir() || !ValidInstance(entry.Name()) {
			continue
		}
		names = append(names, entry.Name())
	}
	if !contains(names, DefaultInstance) {
		names = append(names, DefaultInstance)
	}
	sort.Strings(names)
	return names, nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
