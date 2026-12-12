package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ExtensionsSettings 管理项目 Skills 目录。
// SkillsDir 保存时仅接受绝对路径或空值；空值使用 <workspace>/skills。
// 加载阶段将旧的相对路径与 ~ 路径转换为绝对路径后回写。
type ExtensionsSettings struct {
	SkillsDir string `json:"skillsDir"`
}

// WorkspaceRoot 返回工作区根目录；在 backend-go/ 子目录启动时回退到上一级目录。
func WorkspaceRoot() (string, error) {
	workingDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("获取工作目录失败: %w", err)
	}
	workingDir = filepath.Clean(workingDir)
	if filepath.Base(workingDir) == "backend-go" {
		workingDir = filepath.Dir(workingDir)
	}
	return workingDir, nil
}

// NormalizeExtensionsSettings 清理扩展设置首尾空白。
func NormalizeExtensionsSettings(settings ExtensionsSettings) ExtensionsSettings {
	settings.SkillsDir = strings.TrimSpace(settings.SkillsDir)

	return settings
}

// ValidateExtensionsSettings 校验待保存的项目 Skills 绝对路径（允许留空）。
func ValidateExtensionsSettings(settings ExtensionsSettings) error {
	settings = NormalizeExtensionsSettings(settings)
	if strings.ContainsAny(settings.SkillsDir, "\r\n\x00") {
		return &ConfigError{Message: "Skills 目录路径不能包含控制字符"}
	}
	if settings.SkillsDir != "" {
		if !filepath.IsAbs(settings.SkillsDir) {
			return &ConfigError{Message: "Skills 目录必须填写绝对路径；留空使用工作区下的 skills/"}
		}
		resolved, err := ResolveSkillsDir(settings.SkillsDir)
		if err != nil {
			return err
		}
		if resolved == filepath.Dir(resolved) {
			return &ConfigError{Message: "Skills 目录不能设为文件系统根目录"}
		}
	}
	return nil
}

// ResolveSkillsDir 在运行时将 SkillsDir 解析为干净的绝对路径；空值使用 <workspaceRoot>/skills。
// 同时供加载阶段转换旧的相对路径与 ~ 路径；非空配置保存时必须是绝对路径。
func ResolveSkillsDir(skillsDir string) (string, error) {
	trimmed := strings.TrimSpace(skillsDir)
	if trimmed == "" {
		trimmed = "skills"
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", &ConfigError{Message: "Skills 目录路径不能包含控制字符"}
	}
	if strings.HasPrefix(trimmed, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("解析用户主目录失败: %w", err)
		}
		if trimmed == "~" {
			trimmed = home
		} else if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
			trimmed = filepath.Join(home, trimmed[2:])
		}
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed), nil
	}
	root, err := WorkspaceRoot()
	if err != nil {
		return "", err
	}
	return filepath.Clean(filepath.Join(root, trimmed)), nil
}

// SamePath 判断两个已解析路径在当前平台上是否指向同一位置。
func SamePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
