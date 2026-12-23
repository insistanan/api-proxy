package clients

import (
	"fmt"

	"insistanan/api-proxy/internal/clients/filetxn"
)

// saveClaudeCodeConfiguration 在同一读取快照上合并 settings.json 与 .claude.json 字段并提交，HTTP 层只处理请求和响应。
func saveClaudeCodeConfiguration(req SaveClaudeCodeSettingsRequest) (string, error) {
	claudeCodeSettingsMu.Lock()
	defer claudeCodeSettingsMu.Unlock()

	path := resolveClaudeCodeSettingsPath()
	userPath, err := resolveClaudeCodeUserConfigPath()
	if err != nil {
		return path, fmt.Errorf("解析 Claude Code 用户配置路径失败: %w", err)
	}
	root, raw, err := readClaudeCodeSettings(path)
	if err != nil {
		return path, fmt.Errorf("读取 Claude Code 配置失败: %w", err)
	}
	userRoot, userRaw, err := readClaudeCodeUserConfig(userPath)
	if err != nil {
		return path, fmt.Errorf("读取 Claude Code 用户配置失败: %w", err)
	}
	if req.Revision == "" {
		return path, filetxn.ErrRevisionRequired
	}
	if req.Revision != filetxn.RevisionSet(raw, userRaw) {
		return path, filetxn.ErrConflict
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
	next, err := marshalClientJSON("Claude Code", root)
	if err != nil {
		return path, err
	}
	changes := []filetxn.Change{{Path: path, Previous: raw, Next: next}}

	// 仅在跳过登录状态实际变化时改写 .claude.json，避免无关保存覆盖 Claude Code 自身写入的字段。
	if claudeCodeSkipLogin(userRoot) != req.SkipLogin {
		if req.SkipLogin {
			userRoot[claudeCodeSkipLoginKey] = true
		} else {
			delete(userRoot, claudeCodeSkipLoginKey)
		}
		userNext, err := marshalClientJSON("Claude Code 用户配置", userRoot)
		if err != nil {
			return path, err
		}
		changes = append(changes, filetxn.Change{Path: userPath, Previous: userRaw, Next: userNext})
	}
	return path, filetxn.Commit(changes...)
}
