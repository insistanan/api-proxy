package clients

import (
	"fmt"

	"insistanan/api-proxy/internal/clients/filetxn"
)

// saveClaudeCodeConfiguration 在同一读取快照上合并字段并提交，HTTP 层只处理请求和响应。
func saveClaudeCodeConfiguration(req SaveClaudeCodeSettingsRequest) (string, error) {
	claudeCodeSettingsMu.Lock()
	defer claudeCodeSettingsMu.Unlock()

	path := resolveClaudeCodeSettingsPath()
	root, raw, err := readClaudeCodeSettings(path)
	if err != nil {
		return path, fmt.Errorf("读取 Claude Code 配置失败: %w", err)
	}
	if err := filetxn.CheckRevision(req.Revision, raw); err != nil {
		return path, err
	}
	env := objectValue(root["env"])
	setOptionalString(env, "ANTHROPIC_BASE_URL", req.BaseURL)
	mergeClaudeCodeCredential(env, req)
	mergeClaudeCodeModelDefaults(env, req.ModelDefaults)
	if req.SkipFastModeOrgCheck {
		env[claudeCodeSkipFastModeOrgCheckEnv] = "1"
	} else {
		delete(env, claudeCodeSkipFastModeOrgCheckEnv)
	}
	setOptionalObject(root, "env", env)
	if req.FastMode {
		root[claudeCodeFastModeKey] = true
	} else {
		// 与 Claude Code `/fast` 关闭行为一致：移除 fastMode 键，不阻止会话内临时开启。
		delete(root, claudeCodeFastModeKey)
	}
	_, err = writeClientJSON(path, "Claude Code", raw, root)
	return path, err
}
