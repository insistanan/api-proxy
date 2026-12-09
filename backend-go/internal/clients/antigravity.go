package clients

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"insistanan/api-proxy/internal/clients/filetxn"
)

type AntigravitySettingsResponse struct {
	Revision string          `json:"revision"`
	Path     string          `json:"path"`
	Exists   bool            `json:"exists"`
	Writable bool            `json:"writable"`
	Settings json.RawMessage `json:"settings"`
}

type SaveAntigravitySettingsRequest struct {
	Revision string          `json:"revision"`
	Settings json.RawMessage `json:"settings"`
}

func resolveAntigravitySettingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("解析 Antigravity 用户目录失败: %w", err)
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), nil
}

func validateAntigravitySettings(raw []byte) error {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(raw, &settings); err != nil {
		return fmt.Errorf("Antigravity 配置必须是合法 JSON 对象: %w", err)
	}
	if settings == nil {
		return fmt.Errorf("Antigravity 配置必须是 JSON 对象")
	}
	return nil
}

func GetAntigravitySettings() (AntigravitySettingsResponse, error) {
	path, err := resolveAntigravitySettingsPath()
	if err != nil {
		return AntigravitySettingsResponse{}, err
	}
	raw, err := filetxn.Read(path)
	if err != nil {
		return AntigravitySettingsResponse{}, fmt.Errorf("读取 Antigravity 配置失败: %w", err)
	}
	result := AntigravitySettingsResponse{
		Path: path, Revision: filetxn.Revision(raw), Exists: raw != nil,
		Writable: antigravitySettingsWritable(path), Settings: json.RawMessage(`{}`),
	}
	if raw != nil {
		if err := validateAntigravitySettings(raw); err != nil {
			return AntigravitySettingsResponse{}, err
		}
		result.Settings = raw
	}
	return result, nil
}

// 首次安装前目录可能不存在；检查最近的现有父目录，不在读取时创建配置目录。
func antigravitySettingsWritable(path string) bool {
	dir := filepath.Dir(path)
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return false
			}
			if dir == filepath.Dir(path) {
				return checkAgentPromptWritable(path)
			}
			probe, err := os.CreateTemp(dir, ".antigravity-writable-test-*")
			if err != nil {
				return false
			}
			if err := probe.Close(); err != nil {
				_ = os.Remove(probe.Name())
				return false
			}
			return os.Remove(probe.Name()) == nil
		}
		if !os.IsNotExist(err) || filepath.Dir(dir) == dir {
			return false
		}
		dir = filepath.Dir(dir)
	}
}

func SaveAntigravitySettings(req SaveAntigravitySettingsRequest) (string, error) {
	if len(req.Settings) > 1<<20 {
		return "", invalidClientInput(fmt.Errorf("Antigravity 配置不能超过 1 MiB"))
	}
	if err := validateAntigravitySettings(req.Settings); err != nil {
		return "", invalidClientInput(err)
	}
	path, err := resolveAntigravitySettingsPath()
	if err != nil {
		return "", err
	}
	raw, err := filetxn.Read(path)
	if err != nil {
		return "", fmt.Errorf("读取 Antigravity 配置失败: %w", err)
	}
	if err := filetxn.CheckRevision(req.Revision, raw); err != nil {
		return "", err
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, req.Settings, "", "  "); err != nil {
		return "", invalidClientInput(err)
	}
	formatted.WriteByte('\n')
	if err := filetxn.Replace(path, raw, formatted.Bytes(), filepath.Join(filepath.Dir(path), "backups"), 0600); err != nil {
		return "", fmt.Errorf("保存 Antigravity 配置失败: %w", err)
	}
	return path, nil
}
