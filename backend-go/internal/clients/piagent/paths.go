// Package piagent 管理 pi-agent（Pi Coding Agent）的模型供应商配置。
// pi-agent 使用本地目录 ~/.pi/agent 保存 models.json / auth.json / settings.json，
// 本模块负责对该目录的固定路径解析、安全读写、备份与脱敏，避免与 api-proxy
// 自身渠道配置耦合。
package piagent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/clients/filetxn"
)

// FileKind 标识 pi-agent 目录下的三种配置文件。
type FileKind string

const (
	FileModels   FileKind = "models.json"
	FileAuth     FileKind = "auth.json"
	FileSettings FileKind = "settings.json"
)

var allFileKinds = []FileKind{FileModels, FileAuth, FileSettings}

// ResolveConfigDir 解析 pi-agent 配置目录。
// 优先使用原生 PI_CODING_AGENT_DIR，兼容 PI_AGENT_CONFIG_DIR（容器挂载场景），
// 否则回退到用户主目录下的 .pi/agent。禁止客户端传入任意路径。
func ResolveConfigDir() (string, error) {
	for _, name := range []string{"PI_CODING_AGENT_DIR", "PI_AGENT_CONFIG_DIR"} {
		if configured := strings.TrimSpace(os.Getenv(name)); configured != "" {
			abs, err := filepath.Abs(configured)
			if err != nil {
				return "", fmt.Errorf("解析 %s 失败: %w", name, err)
			}
			return abs, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法解析用户主目录: %w", err)
	}
	return filepath.Join(home, ".pi", "agent"), nil
}

// Status 描述 pi-agent 配置目录及三个文件的存在与可写状态。
type Status struct {
	ConfigDir string                `json:"configDir"`
	Exists    bool                  `json:"exists"`
	Writable  bool                  `json:"writable"`
	Files     map[string]FileStatus `json:"files"`
}

// FileStatus 描述单个配置文件的存在、可写性与 SHA-256 revision。
type FileStatus struct {
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	Writable bool   `json:"writable"`
	Revision string `json:"revision"`
}

// InspectStatus 每次只探测一次目录写权限；实际保存仍需处理权限变化。
func InspectStatus() (Status, error) {
	dir, err := ResolveConfigDir()
	if err != nil {
		return Status{}, err
	}
	probeDir, err := configProbeDir(dir)
	if err != nil {
		return Status{}, fmt.Errorf("检查 pi-agent 配置目录失败: %w", err)
	}
	createErr, cleanupErr := filetxn.ProbeDirWritable(probeDir, ".piagent-write-probe-*")
	if cleanupErr != nil {
		return Status{}, fmt.Errorf("清理 pi-agent 写权限探针失败: %w", cleanupErr)
	}
	status := Status{
		ConfigDir: dir,
		Exists:    probeDir == dir,
		Writable:  createErr == nil,
		Files:     make(map[string]FileStatus, len(allFileKinds)),
	}
	for _, kind := range allFileKinds {
		path := filepath.Join(dir, string(kind))
		fileStatus := FileStatus{
			Path:     path,
			Exists:   status.Exists && fileExists(path),
			Writable: status.Writable,
		}
		if fileStatus.Exists {
			revision, err := RevisionOf(path)
			if err != nil {
				return Status{}, fmt.Errorf("读取 %s 修订失败: %w", kind, err)
			}
			fileStatus.Revision = revision
		}
		status.Files[string(kind)] = fileStatus
	}
	return status, nil
}

// 首次保存才创建配置目录。仅在路径确实缺失时向上查找，不能跳过失效链接或权限错误。
func configProbeDir(dir string) (string, error) {
	for {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			parent := filepath.Dir(dir)
			if parent == dir {
				return "", err
			}
			dir = parent
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			info, err = os.Stat(dir)
			if err != nil {
				return "", err
			}
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%s 不是目录", dir)
		}
		return dir, nil
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
