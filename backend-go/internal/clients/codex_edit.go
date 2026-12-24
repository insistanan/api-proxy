package clients

import (
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/clients/filetxn"
)

func saveCodexConfiguration(req SaveCodexSettingsRequest) (string, string, error) {
	codexSettingsMu.Lock()
	defer codexSettingsMu.Unlock()

	configPath, authPath, _, err := resolveCodexPaths()
	if err != nil {
		return "", "", fmt.Errorf("解析 Codex 配置目录失败: %w", err)
	}
	config, configRaw, _, err := readCodexConfig(configPath)
	if err != nil {
		return configPath, authPath, fmt.Errorf("读取 Codex config.toml 失败: %w", err)
	}
	auth, authRaw, _, err := readCodexAuth(authPath)
	if err != nil {
		return configPath, authPath, fmt.Errorf("读取 Codex auth.json 失败: %w", err)
	}
	if req.Revision == "" {
		return configPath, authPath, filetxn.ErrRevisionRequired
	}
	if req.Revision != filetxn.RevisionSet(configRaw, authRaw) {
		return configPath, authPath, filetxn.ErrConflict
	}
	provider := strings.TrimSpace(req.Provider)
	baseURL := strings.TrimSpace(req.BaseURL)
	updatedConfig, err := mergeCodexConfig(config, configRaw, provider, baseURL, req.SetActive, codexWillHaveAPIKey(auth, req), req.Runtime, req.APIKeyAction)
	if err != nil {
		return configPath, authPath, fmt.Errorf("%w: %w", errClientEdit, err)
	}
	changes := []filetxn.Change{{Path: configPath, Previous: configRaw, Next: updatedConfig}}
	if req.APIKeyAction == "replace" || req.APIKeyAction == "remove" {
		updatedAuth, err := mergeCodexAPIKey(auth, authRaw, req)
		if err != nil {
			return configPath, authPath, fmt.Errorf("更新 Codex auth.json 失败: %w", err)
		}
		changes = append(changes, filetxn.Change{Path: authPath, Previous: authRaw, Next: updatedAuth})
	}
	return configPath, authPath, filetxn.Commit(changes...)
}
