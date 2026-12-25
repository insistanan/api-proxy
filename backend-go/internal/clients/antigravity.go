package clients

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/infra/upstreamreq"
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
		Writable: checkAgentPromptWritable(path), Settings: json.RawMessage(`{}`),
	}
	if raw != nil {
		if err := validateAntigravitySettings(raw); err != nil {
			return AntigravitySettingsResponse{}, err
		}
		result.Settings = raw
	}
	return result, nil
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

const antigravityPromptOrigin = "https://phistory.cc"

// 只提取身份段；归档中的工具定义、示例对话与 CLI 专属工作流不属于代理身份。
func FetchAntigravityIdentityUsing(ctx context.Context, version string, get func(context.Context, string) ([]byte, int, error)) (string, string, error) {
	if version == "" {
		return "", "", fmt.Errorf("Antigravity 提示词版本不能为空")
	}
	if err := upstreamreq.ValidateDisguiseVersion(version); err != nil {
		return "", "", err
	}
	source := antigravityPromptOrigin + "/captures/antigravity/" + version + "/variants/default/prompt.md"
	body, status, err := get(ctx, source)
	if err != nil {
		return "", source, fmt.Errorf("获取 Antigravity %s 身份提示词失败: %w", version, err)
	}
	if status != 200 {
		return "", source, fmt.Errorf("获取 Antigravity %s 身份提示词失败: HTTP %d", version, status)
	}
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	start := strings.Index(text, "<identity>")
	end := strings.Index(text, "</identity>")
	if start < 0 || end < start || strings.Count(text, "<identity>") != 1 || strings.Count(text, "</identity>") != 1 {
		return "", source, fmt.Errorf("Antigravity %s 归档缺少唯一的 identity 段", version)
	}
	identity := text[start : end+len("</identity>")]
	if err := upstreamreq.ValidateAntigravityIdentity(identity); err != nil {
		return "", source, err
	}
	return identity, source, nil
}
