package clients

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/protocol/codec"
)

var claudeCodeSettingsMu sync.Mutex

var claudeCodeModelFamilies = []string{"FABLE", "OPUS", "SONNET", "HAIKU"}

type ClaudeCodeSettingsResponse struct {
	Revision             string                       `json:"revision"`
	Path                 string                       `json:"path"`
	Exists               bool                         `json:"exists"`
	JSONC                bool                         `json:"jsonc"`
	BaseURL              string                       `json:"baseUrl"`
	CredentialKind       string                       `json:"credentialKind"`
	CredentialMasked     string                       `json:"credentialMasked"`
	CredentialPresent    bool                         `json:"credentialPresent"`
	FastMode             bool                         `json:"fastMode"`
	SkipFastModeOrgCheck bool                         `json:"skipFastModeOrgCheck"`
	SkipLogin            bool                         `json:"skipLogin"`
	ModelDefaults        []ClaudeCodeModelDefaultView `json:"modelDefaults"`
	Runtime              ClaudeCodeRuntime            `json:"runtime"`
	ModelOverride        string                       `json:"modelOverride"`
	EffortOverride       string                       `json:"effortOverride"`
	CompactDisabled      bool                         `json:"compactDisabled"`
}

type ClaudeCodeModelDefaultView struct {
	Family     string `json:"family"`
	Model      string `json:"model"`
	Name       string `json:"name"`
	Supports1M bool   `json:"supports1M"`
}

type SaveClaudeCodeSettingsRequest struct {
	Revision             string                       `json:"revision"`
	BaseURL              string                       `json:"baseUrl"`
	CredentialKind       string                       `json:"credentialKind"`
	CredentialAction     string                       `json:"credentialAction"`
	Credential           string                       `json:"credential"`
	FastMode             bool                         `json:"fastMode"`
	SkipFastModeOrgCheck bool                         `json:"skipFastModeOrgCheck"`
	SkipLogin            bool                         `json:"skipLogin"`
	ModelDefaults        []SaveClaudeCodeModelDefault `json:"modelDefaults"`
	Runtime              *ClaudeCodeRuntime           `json:"runtime"`
}

type SaveClaudeCodeModelDefault = ClaudeCodeModelDefaultView

const (
	// claudeCode1MSuffix 是 Claude Code 客户端识别 1M 上下文的模型名后缀。
	// 写入 ANTHROPIC_DEFAULT_{FAMILY}_MODEL 时追加；读取时反向剥离以还原 supports1M 标记。
	claudeCode1MSuffix = "[1m]"

	claudeCodeFastModeKey             = "fastMode"
	claudeCodeSkipFastModeOrgCheckEnv = "CLAUDE_CODE_SKIP_FAST_MODE_ORG_CHECK"
	// claudeCodeSkipLoginKey 位于 ~/.claude.json，置为 true 可跳过官方登录与首次引导。
	claudeCodeSkipLoginKey = "hasCompletedOnboarding"
)

// parseClaudeCode1MSuffix 从模型名中识别 [1m] 后缀，返回去后缀的模型名与是否支持 1M。
func parseClaudeCode1MSuffix(model string) (string, bool) {
	trimmed := strings.TrimSpace(model)
	base := trimmed
	for len(base) >= len(claudeCode1MSuffix) {
		end := len(base) - len(claudeCode1MSuffix)
		if !strings.EqualFold(base[end:], claudeCode1MSuffix) {
			break
		}
		base = strings.TrimSpace(base[:end])
	}
	return base, base != trimmed
}

// GetClaudeCodeSettings 返回 settings.json 中的代理与模型配置，以及 .claude.json 的跳过登录状态。
func GetClaudeCodeSettings() (ClaudeCodeSettingsResponse, error) {
	claudeCodeSettingsMu.Lock()
	defer claudeCodeSettingsMu.Unlock()

	path := resolveClaudeCodeSettingsPath()
	root, raw, err := readClaudeCodeSettings(path)
	if err != nil {
		return ClaudeCodeSettingsResponse{}, fmt.Errorf("读取 Claude Code 配置失败: %w", err)
	}
	userPath, err := resolveClaudeCodeUserConfigPath()
	if err != nil {
		return ClaudeCodeSettingsResponse{}, fmt.Errorf("解析 Claude Code 用户配置路径失败: %w", err)
	}
	userRoot, userRaw, err := readClaudeCodeUserConfig(userPath)
	if err != nil {
		return ClaudeCodeSettingsResponse{}, fmt.Errorf("读取 Claude Code 用户配置失败: %w", err)
	}
	env := objectValue(root["env"])
	credentialKind, credential := claudeCodeCredential(env)
	return ClaudeCodeSettingsResponse{
		Revision:             filetxn.RevisionSet(raw, userRaw),
		Path:                 path,
		Exists:               raw != nil,
		JSONC:                isJSONC(raw),
		BaseURL:              codec.StringValue(env["ANTHROPIC_BASE_URL"]),
		CredentialKind:       credentialKind,
		CredentialMasked:     piagent.MaskSecret(credential),
		CredentialPresent:    credential != "",
		FastMode:             claudeCodeFastMode(root),
		SkipFastModeOrgCheck: claudeCodeEnvTruthy(env[claudeCodeSkipFastModeOrgCheckEnv]),
		SkipLogin:            claudeCodeSkipLogin(userRoot),
		ModelDefaults:        claudeCodeModelDefaults(env),
		Runtime:              claudeRuntime(root, env),
		ModelOverride:        codec.StringValue(env["ANTHROPIC_MODEL"]),
		EffortOverride:       codec.StringValue(env["CLAUDE_CODE_EFFORT_LEVEL"]),
		CompactDisabled:      claudeCodeEnvTruthy(env["DISABLE_COMPACT"]) || claudeCodeEnvTruthy(env["CLAUDE_CODE_DISABLE_UNKNOWN_MODEL_WINDOW_ENFORCEMENT"]),
	}, nil
}

// SaveClaudeCodeSettings 校验后更新代理、模型 env 键，并按需维护 .claude.json 的跳过登录标记。
func SaveClaudeCodeSettings(req SaveClaudeCodeSettingsRequest) (string, error) {
	if err := validateClaudeCodeRequest(req); err != nil {
		return "", invalidClientInput(err)
	}
	return saveClaudeCodeConfiguration(req)
}

func resolveClaudeCodeSettingsPath() string {
	if dir, err := agentpaths.Root("claude"); err == nil {
		return filepath.Join(dir, "settings.json")
	}
	return absolutePath(filepath.Join(".claude", "settings.json"))
}

// resolveClaudeCodeUserConfigPath 返回用户级 .claude.json 的路径。
// 该文件不固定在 ~/.claude 目录：未设置 CLAUDE_CONFIG_DIR 时位于用户主目录，设置后位于该目录内。
func resolveClaudeCodeUserConfigPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return absolutePath(filepath.Join(dir, ".claude.json")), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("解析用户目录失败: %w", err)
	}
	return filepath.Join(home, ".claude.json"), nil
}

func readClaudeCodeUserConfig(path string) (map[string]any, []byte, error) {
	return readClientJSONC(path, "Claude Code 用户配置根节点必须是 JSON 对象", func(root map[string]any) error {
		if value, exists := root[claudeCodeSkipLoginKey]; exists {
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s 必须是布尔值", claudeCodeSkipLoginKey)
			}
		}
		return nil
	})
}

func claudeCodeSkipLogin(root map[string]any) bool {
	enabled, _ := root[claudeCodeSkipLoginKey].(bool)
	return enabled
}

func readClaudeCodeSettings(path string) (map[string]any, []byte, error) {
	return readClientJSONC(path, "配置根节点必须是 JSON 对象", func(root map[string]any) error {
		if value, exists := root[claudeCodeFastModeKey]; exists {
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("%s 必须是布尔值", claudeCodeFastModeKey)
			}
		}
		if value, exists := root["env"]; exists {
			env, ok := value.(map[string]any)
			if !ok {
				return fmt.Errorf("env 必须是对象")
			}
			for key := range env {
				if err := configStringFields(env, "env", key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func claudeCodeFastMode(root map[string]any) bool {
	enabled, _ := root[claudeCodeFastModeKey].(bool)
	return enabled
}

func claudeCodeEnvTruthy(raw any) bool {
	switch strings.ToLower(strings.TrimSpace(codec.StringValue(raw))) {
	case "1", "true":
		return true
	default:
		return false
	}
}

func validateClaudeCodeRequest(req SaveClaudeCodeSettingsRequest) error {
	if req.CredentialKind != "authToken" && req.CredentialKind != "apiKey" {
		return errors.New("密钥类型仅支持认证令牌或 API Key")
	}
	if req.CredentialAction != "" && req.CredentialAction != "keep" && req.CredentialAction != "replace" && req.CredentialAction != "remove" {
		return errors.New("密钥操作无效")
	}
	seen := make(map[string]struct{}, len(req.ModelDefaults))
	for _, model := range req.ModelDefaults {
		family := strings.ToUpper(strings.TrimSpace(model.Family))
		if !slices.Contains(claudeCodeModelFamilies, family) {
			return fmt.Errorf("不支持的模型系列: %s", model.Family)
		}
		if _, exists := seen[family]; exists {
			return fmt.Errorf("模型系列重复: %s", family)
		}
		seen[family] = struct{}{}
	}
	return nil
}

func claudeCodeCredential(env map[string]interface{}) (string, string) {
	if token := codec.StringValue(env["ANTHROPIC_AUTH_TOKEN"]); token != "" {
		return "authToken", token
	}
	return "apiKey", codec.StringValue(env["ANTHROPIC_API_KEY"])
}

func mergeClaudeCodeCredential(env map[string]interface{}, req SaveClaudeCodeSettingsRequest) {
	if req.CredentialAction == "remove" {
		delete(env, "ANTHROPIC_AUTH_TOKEN")
		delete(env, "ANTHROPIC_API_KEY")
		return
	}
	if req.CredentialAction != "replace" {
		return
	}
	if req.CredentialKind == "apiKey" {
		setOptionalString(env, "ANTHROPIC_API_KEY", req.Credential)
		delete(env, "ANTHROPIC_AUTH_TOKEN")
		return
	}
	setOptionalString(env, "ANTHROPIC_AUTH_TOKEN", req.Credential)
	delete(env, "ANTHROPIC_API_KEY")
}

func claudeCodeModelDefaults(env map[string]interface{}) []ClaudeCodeModelDefaultView {
	defaults := make([]ClaudeCodeModelDefaultView, 0, len(claudeCodeModelFamilies))
	for _, family := range claudeCodeModelFamilies {
		rawModel := codec.StringValue(env["ANTHROPIC_DEFAULT_"+family+"_MODEL"])
		model, supports1M := parseClaudeCode1MSuffix(rawModel)
		defaults = append(defaults, ClaudeCodeModelDefaultView{
			Family:     strings.ToLower(family),
			Model:      model,
			Name:       codec.StringValue(env["ANTHROPIC_DEFAULT_"+family+"_MODEL_NAME"]),
			Supports1M: supports1M,
		})
	}
	return defaults
}

func mergeClaudeCodeModelDefaults(env map[string]interface{}, defaults []SaveClaudeCodeModelDefault) {
	for _, model := range defaults {
		family := strings.ToUpper(strings.TrimSpace(model.Family))
		// 支持任一 family 的 1M 上下文时，向模型标识追加 [1m] 后缀，
		// Claude Code 客户端据此启用 1M 模式；保存时按 family 独立判断。
		modelID, _ := parseClaudeCode1MSuffix(model.Model)
		if model.Supports1M && modelID != "" {
			modelID += claudeCode1MSuffix
		}
		setOptionalString(env, "ANTHROPIC_DEFAULT_"+family+"_MODEL", modelID)
		setOptionalString(env, "ANTHROPIC_DEFAULT_"+family+"_MODEL_NAME", model.Name)
	}
}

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
	if req.Runtime != nil {
		if err := req.Runtime.merge(root, env); err != nil {
			return path, invalidClientInput(err)
		}
	}
	if err := validateClaudeWindows(root, env); err != nil {
		return path, invalidClientInput(err)
	}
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
