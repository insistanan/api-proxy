package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

// RegisterSettings 注册各客户端的本地配置接口，保留各自的读取错误和写入结果。
func RegisterSettings(group *gin.RouterGroup) {
	registerSettings(group, "antigravity", "Antigravity", clients.GetAntigravitySettings, respondClientReadError, savedPath(clients.SaveAntigravitySettings))
	registerSettings(group, "opencode", "OpenCode", clients.GetOpenCodeConfig, respondClientInternalError, savedPair(clients.SaveOpenCodeConfig, "path", "revision"))
	registerSettings(group, "claude-code", "Claude Code", clients.GetClaudeCodeSettings, respondClientInternalError, savedPath(clients.SaveClaudeCodeSettings))
	group.GET("/settings/codex", common.JSONQuery(clients.GetCodexSettings, respondClientReadError))
	group.PUT("/settings/codex", saveSettings("GPT 配置请求无效", savedPair(clients.SaveCodexSettings, "configPath", "authPath")))
	group.PUT("/settings/codex/model-catalog", SaveCodexModelCatalog())
	registerSettings(group, "dsh", "DSH", clients.GetDSHSettings, respondClientReadError, savedPair(clients.SaveDSHSettings, "path", "credentialsPath"))
}

func registerSettings[R, W any](group *gin.RouterGroup, key, label string, read func() (R, error), onError func(*gin.Context, error), save func(W) (gin.H, error)) {
	path := "/settings/" + key
	group.GET(path, readClientData(read, onError))
	group.PUT(path, saveSettings(label+" 配置请求无效", save))
}

func savedPath[T any](save func(T) (string, error)) func(T) (gin.H, error) {
	return func(req T) (gin.H, error) {
		path, err := save(req)
		return gin.H{"path": path}, err
	}
}

func savedPair[T any](save func(T) (string, string, error), first, second string) func(T) (gin.H, error) {
	return func(req T) (gin.H, error) {
		left, right, err := save(req)
		return gin.H{first: left, second: right}, err
	}
}
