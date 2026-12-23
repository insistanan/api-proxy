package clients

import (
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

// RegisterSettings 注册各客户端的本地配置接口，保留各自的读取错误和写入结果。
func RegisterSettings(group common.Router) {
	registerSettings(group, "antigravity", "Antigravity", clients.GetAntigravitySettings, respondClientReadError, savedPath(clients.SaveAntigravitySettings))
	registerSettings(group, "opencode", "OpenCode", clients.GetOpenCodeConfig, respondClientInternalError, savedPair(clients.SaveOpenCodeConfig, "path", "revision"))
	registerSettings(group, "claude-code", "Claude Code", clients.GetClaudeCodeSettings, respondClientInternalError, savedPath(clients.SaveClaudeCodeSettings))
	group.Get("/settings/codex", common.JSONQuery(clients.GetCodexSettings, respondClientReadError))
	group.Put("/settings/codex", saveSettings("GPT 配置请求无效", savedPair(clients.SaveCodexSettings, "configPath", "authPath")))
	group.Put("/settings/codex/model-catalog", SaveCodexModelCatalog())
	registerSettings(group, "dsh", "DSH", clients.GetDSHSettings, respondClientReadError, savedPair(clients.SaveDSHSettings, "path", "credentialsPath"))
}

func registerSettings[R, W any](group common.Router, key, label string, read func() (R, error), onError func(*common.Context, error), save func(W) (map[string]any, error)) {
	path := "/settings/" + key
	group.Get(path, readClientData(read, onError))
	group.Put(path, saveSettings(label+" 配置请求无效", save))
}

func savedPath[T any](save func(T) (string, error)) func(T) (map[string]any, error) {
	return func(req T) (map[string]any, error) {
		path, err := save(req)
		return map[string]any{"path": path}, err
	}
}

func savedPair[T any](save func(T) (string, string, error), first, second string) func(T) (map[string]any, error) {
	return func(req T) (map[string]any, error) {
		left, right, err := save(req)
		return map[string]any{first: left, second: right}, err
	}
}
