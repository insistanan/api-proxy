package clients

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/piagent"
)

const (
	codexAPIKeyField    = "OPENAI_API_KEY"
	codexAuthModeField  = "auth_mode"
	codexAuthModeAPIKey = "apikey"
	codexDefaultWireAPI = "responses"
)

var (
	codexSettingsMu        sync.Mutex
	codexProviderID        = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	codexReservedProviders = map[string]bool{
		"openai":   true,
		"ollama":   true,
		"lmstudio": true,
	}
)

type CodexSettingsResponse struct {
	Revision             string               `json:"revision"`
	CatalogRevision      string               `json:"catalogRevision"`
	ConfigPath           string               `json:"configPath"`
	ConfigExists         bool                 `json:"configExists"`
	AuthPath             string               `json:"authPath"`
	AuthExists           bool                 `json:"authExists"`
	ModelsPath           string               `json:"modelsPath"`
	ModelsExists         bool                 `json:"modelsExists"`
	ActiveProvider       string               `json:"activeProvider"`
	SelectedProvider     string               `json:"selectedProvider"`
	Providers            []CodexProviderView  `json:"providers"`
	APIKeyMasked         string               `json:"apiKeyMasked"`
	APIKeyPresent        bool                 `json:"apiKeyPresent"`
	Runtime              CodexRuntimeSettings `json:"runtime"`
	Model                string               `json:"model"`
	ModelCatalogJSON     string               `json:"modelCatalogJson"`
	ExternalCatalog      bool                 `json:"externalCatalog"`
	ModelReasoningEffort string               `json:"modelReasoningEffort"`
	ServiceTier          string               `json:"serviceTier"`
	CatalogModels        []CodexModelView     `json:"catalogModels"`
	BuiltinModels        []CodexModelView     `json:"builtinModels"`
	BuiltinUpdateCount   int                  `json:"builtinUpdateCount"`
	ModelsError          string               `json:"modelsError"`
	BuiltinError         string               `json:"builtinError"`
}

// CodexRuntimeSettings 管理 Codex CLI 后台守护进程、遥测与更新检查开关。
type CodexRuntimeSettings struct {
	DaemonAutoStart    bool `json:"daemonAutoStart"`
	StatsigGates       bool `json:"statsigGates"`
	AnalyticsEnabled   bool `json:"analyticsEnabled"`
	FeedbackEnabled    bool `json:"feedbackEnabled"`
	OtelEnabled        bool `json:"otelEnabled"`
	UpdateCheckEnabled bool `json:"updateCheckEnabled"`
}

type CodexProviderView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
}

type SaveCodexSettingsRequest struct {
	Revision     string                `json:"revision"`
	Provider     string                `json:"provider"`
	BaseURL      string                `json:"baseUrl"`
	APIKeyAction string                `json:"apiKeyAction"`
	APIKey       string                `json:"apiKey"`
	SetActive    bool                  `json:"setActive"`
	Runtime      *CodexRuntimeSettings `json:"runtime,omitempty"`
}

type codexConfigDocument struct {
	Model                   string                         `toml:"model"`
	ModelProvider           string                         `toml:"model_provider"`
	ModelCatalogJSON        string                         `toml:"model_catalog_json"`
	ModelReasoningEffort    string                         `toml:"model_reasoning_effort"`
	ServiceTier             string                         `toml:"service_tier"`
	CheckForUpdateOnStartup *bool                          `toml:"check_for_update_on_startup"`
	Analytics               codexEnabledSection            `toml:"analytics"`
	Feedback                codexEnabledSection            `toml:"feedback"`
	Otel                    codexOtelSection               `toml:"otel"`
	Features                codexFeaturesSection           `toml:"features"`
	ModelProviders          map[string]codexProviderConfig `toml:"model_providers"`
}

type codexEnabledSection struct {
	Enabled *bool `toml:"enabled"`
}

// codexOtelSection 的 exporter 字段允许字符串或嵌套表，避免用户自定义 OTLP 配置导致解析失败。
type codexOtelSection struct {
	Exporter        any   `toml:"exporter"`
	TraceExporter   any   `toml:"trace_exporter"`
	MetricsExporter any   `toml:"metrics_exporter"`
	LogUserPrompt   *bool `toml:"log_user_prompt"`
}

type codexFeaturesSection struct {
	DaemonAutoStart *bool `toml:"daemon_auto_start"`
	StatsigGates    *bool `toml:"statsig_gates"`
	InAppUpdates    *bool `toml:"in_app_updates"`
}

type codexProviderConfig struct {
	Name                    string         `toml:"name"`
	BaseURL                 string         `toml:"base_url"`
	WireAPI                 string         `toml:"wire_api"`
	EnvKey                  string         `toml:"env_key"`
	ExperimentalBearerToken string         `toml:"experimental_bearer_token"`
	RequiresOpenAIAuth      *bool          `toml:"requires_openai_auth"`
	Auth                    map[string]any `toml:"auth"`
	GatewayOAuth            map[string]any `toml:"gateway_oauth"`
}

// hasAlternativeAuth 判断 provider 是否已配置非 OpenAI 凭据鉴权；
// Codex 禁止同时配置 [model_providers.<id>.auth] 与 requires_openai_auth，存在其他鉴权时不得自动补写。
func (p codexProviderConfig) hasAlternativeAuth() bool {
	return strings.TrimSpace(p.EnvKey) != "" ||
		strings.TrimSpace(p.ExperimentalBearerToken) != "" ||
		len(p.Auth) > 0 ||
		len(p.GatewayOAuth) > 0
}

// GetCodexSettings 读取当前服务运行用户的 Codex 凭据状态与 provider 配置。
func GetCodexSettings(ctx context.Context) (CodexSettingsResponse, error) {
	codexSettingsMu.Lock()
	defer codexSettingsMu.Unlock()

	configPath, authPath, modelsPath, err := resolveCodexPaths()
	if err != nil {
		return CodexSettingsResponse{}, fmt.Errorf("解析 Codex 配置目录失败: %w", err)
	}
	config, configRaw, configExists, err := readCodexConfig(configPath)
	if err != nil {
		return CodexSettingsResponse{}, fmt.Errorf("读取 Codex config.toml 失败: %w", err)
	}
	auth, authRaw, authExists, err := readCodexAuth(authPath)
	if err != nil {
		return CodexSettingsResponse{}, fmt.Errorf("读取 Codex auth.json 失败: %w", err)
	}
	// 清单失败单独透出，避免把探测异常当作没有模型。
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	builtin, builtinErr := loadCodexBuiltinCatalog(ctx, false)
	catalogModels, modelsExists, builtinUpdateCount, modelsError := codexModelCatalogStatus(modelsPath, builtin)
	modelsRaw, err := filetxn.Read(modelsPath)
	if err != nil {
		return CodexSettingsResponse{}, clientFileError(err)
	}
	var builtinModels []CodexModelView
	var builtinError string
	if builtinErr != nil {
		builtinModels = []CodexModelView{}
		builtinError = builtinErr.Error()
	} else {
		builtinModels = builtin.builtinViews()
	}
	providers := codexProviderViews(config)
	selectedProvider := selectCodexProvider(config.ModelProvider, providers)
	apiKey := codexAuthStringField(auth, codexAPIKeyField)
	return CodexSettingsResponse{
		Revision:             filetxn.RevisionSet(configRaw, authRaw),
		CatalogRevision:      filetxn.RevisionSet(configRaw, modelsRaw),
		ConfigPath:           configPath,
		ConfigExists:         configExists,
		AuthPath:             authPath,
		AuthExists:           authExists,
		ModelsPath:           modelsPath,
		ModelsExists:         modelsExists,
		ActiveProvider:       strings.TrimSpace(config.ModelProvider),
		SelectedProvider:     selectedProvider,
		Providers:            providers,
		APIKeyMasked:         piagent.MaskSecret(apiKey),
		APIKeyPresent:        apiKey != "",
		Runtime:              extractCodexRuntimeSettings(config),
		Model:                strings.TrimSpace(config.Model),
		ModelCatalogJSON:     strings.TrimSpace(config.ModelCatalogJSON),
		ExternalCatalog:      codexUsesExternalCatalog(config.ModelCatalogJSON, modelsPath),
		ModelReasoningEffort: strings.TrimSpace(config.ModelReasoningEffort),
		ServiceTier:          strings.TrimSpace(config.ServiceTier),
		CatalogModels:        catalogModels,
		BuiltinModels:        builtinModels,
		BuiltinUpdateCount:   builtinUpdateCount,
		ModelsError:          modelsError,
		BuiltinError:         builtinError,
	}, nil
}

// SaveCodexSettings 更新 config.toml 所选 provider（及可选的根级 model_provider）与 auth.json 凭据。
func SaveCodexSettings(req SaveCodexSettingsRequest) (string, string, error) {
	if err := validateCodexRequest(req); err != nil {
		return "", "", invalidClientInput(err)
	}
	return saveCodexConfiguration(req)
}

func resolveCodexPaths() (string, string, string, error) {
	configDir, err := agentpaths.Root("codex")
	if err != nil {
		return "", "", "", err
	}
	return filepath.Join(configDir, "config.toml"), filepath.Join(configDir, "auth.json"), filepath.Join(configDir, codexModelCatalogFileName), nil
}

// codexModelCatalogStatus 读取模型目录并返回条目视图（builtin 参数用于标记内置复制品）
// 与待同步的内置条目数；解析失败时返回空列表与错误信息，不阻断整个设置页
// （错误通过 modelsError 字段透出给前端）。
func codexModelCatalogStatus(modelsPath string, builtin *codexBuiltinCatalog) ([]CodexModelView, bool, int, string) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return []CodexModelView{}, false, 0, err.Error()
	}
	return catalog.modelViews(builtin), catalog.exists, catalog.builtinPendingUpdates(builtin), ""
}

func readCodexConfig(path string) (codexConfigDocument, []byte, bool, error) {
	raw, err := filetxn.Read(path)
	if err != nil {
		return codexConfigDocument{}, nil, false, err
	}
	if raw == nil {
		return codexConfigDocument{ModelProviders: map[string]codexProviderConfig{}}, nil, false, nil
	}
	var config codexConfigDocument
	if err := toml.Unmarshal(raw, &config); err != nil {
		return codexConfigDocument{}, raw, true, fmt.Errorf("TOML 格式无效: %w", err)
	}
	if config.ModelProviders == nil {
		config.ModelProviders = map[string]codexProviderConfig{}
	}
	return config, raw, true, nil
}

func readCodexAuth(path string) (map[string]json.RawMessage, []byte, bool, error) {
	raw, err := filetxn.Read(path)
	if err != nil {
		return nil, nil, false, err
	}
	if raw == nil {
		return map[string]json.RawMessage{}, nil, false, nil
	}
	var auth map[string]json.RawMessage
	if err := json.Unmarshal(raw, &auth); err != nil {
		return nil, raw, true, fmt.Errorf("JSON 格式无效: %w", err)
	}
	if auth == nil {
		return nil, raw, true, errors.New("auth.json 根节点必须是对象，不能为 null")
	}
	return auth, raw, true, nil
}

func codexProviderViews(config codexConfigDocument) []CodexProviderView {
	providers := make([]CodexProviderView, 0, len(config.ModelProviders))
	for id, provider := range config.ModelProviders {
		providers = append(providers, CodexProviderView{ID: id, Name: provider.Name, BaseURL: provider.BaseURL})
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i].ID < providers[j].ID })
	return providers
}

func selectCodexProvider(active string, providers []CodexProviderView) string {
	active = strings.TrimSpace(active)
	for _, provider := range providers {
		if provider.ID == active {
			return active
		}
	}
	if len(providers) == 1 {
		return providers[0].ID
	}
	return ""
}

func validateCodexRequest(req SaveCodexSettingsRequest) error {
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		if req.Runtime == nil {
			return errors.New("请选择或输入 provider")
		}
	} else {
		if !codexProviderID.MatchString(provider) {
			return errors.New("provider 仅支持字母、数字、下划线和连字符")
		}
		if codexReservedProviders[provider] {
			return fmt.Errorf("provider %q 为 Codex 内置保留名称，不能覆盖，请改用其他名称（如 local）", provider)
		}
	}
	if req.APIKeyAction != "" && req.APIKeyAction != "keep" && req.APIKeyAction != "replace" && req.APIKeyAction != "remove" {
		return errors.New("API Key 操作无效")
	}
	if req.APIKeyAction == "replace" && strings.TrimSpace(req.APIKey) == "" {
		return errors.New("替换 API Key 时密钥不能为空")
	}
	return nil
}

func codexAuthStringField(auth map[string]json.RawMessage, field string) string {
	rawValue, exists := auth[field]
	if !exists {
		return ""
	}
	var value string
	if err := json.Unmarshal(rawValue, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func codexWillHaveAPIKey(auth map[string]json.RawMessage, req SaveCodexSettingsRequest) bool {
	switch req.APIKeyAction {
	case "replace":
		return strings.TrimSpace(req.APIKey) != ""
	case "remove":
		return false
	default:
		return codexAuthStringField(auth, codexAPIKeyField) != ""
	}
}

func mergeCodexAPIKey(auth map[string]json.RawMessage, raw []byte, req SaveCodexSettingsRequest) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}\n")
	}
	var (
		updated []byte
		err     error
	)
	switch req.APIKeyAction {
	case "replace":
		updated, err = sjson.SetBytes(raw, codexAuthModeField, codexAuthModeAPIKey)
		if err == nil {
			updated, err = sjson.SetBytes(updated, codexAPIKeyField, strings.TrimSpace(req.APIKey))
		}
	case "remove":
		updated, err = sjson.DeleteBytes(raw, codexAPIKeyField)
		if err == nil && codexAuthStringField(auth, codexAuthModeField) == codexAuthModeAPIKey {
			updated, err = sjson.DeleteBytes(updated, codexAuthModeField)
		}
	default:
		return raw, nil
	}
	if err != nil {
		return nil, err
	}
	if len(updated) > 0 && updated[len(updated)-1] != '\n' {
		updated = append(updated, '\n')
	}
	return updated, nil
}

func codexBoolOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}

func codexOtelExporterNone(value any) bool {
	text, ok := value.(string)
	return ok && strings.EqualFold(strings.TrimSpace(text), "none")
}

func extractCodexRuntimeSettings(config codexConfigDocument) CodexRuntimeSettings {
	otelDisabled := codexOtelExporterNone(config.Otel.Exporter) &&
		codexOtelExporterNone(config.Otel.TraceExporter) &&
		codexOtelExporterNone(config.Otel.MetricsExporter) &&
		!codexBoolOrDefault(config.Otel.LogUserPrompt, false)
	updateCheckDisabled := !codexBoolOrDefault(config.CheckForUpdateOnStartup, true) &&
		!codexBoolOrDefault(config.Features.InAppUpdates, true)
	return CodexRuntimeSettings{
		DaemonAutoStart:    codexBoolOrDefault(config.Features.DaemonAutoStart, true),
		StatsigGates:       codexBoolOrDefault(config.Features.StatsigGates, true),
		AnalyticsEnabled:   codexBoolOrDefault(config.Analytics.Enabled, true),
		FeedbackEnabled:    codexBoolOrDefault(config.Feedback.Enabled, true),
		OtelEnabled:        !otelDisabled,
		UpdateCheckEnabled: !updateCheckDisabled,
	}
}

func mergeCodexConfig(config codexConfigDocument, raw []byte, provider, baseURL string, setActive, willHaveAPIKey bool, runtime *CodexRuntimeSettings, apiKeyAction string) ([]byte, error) {
	updated := raw
	var err error
	currentRuntime := extractCodexRuntimeSettings(config)
	runtimeChanged := runtime != nil && *runtime != currentRuntime

	skipProvider := false
	if provider == "" {
		if !runtimeChanged {
			return nil, errors.New("请选择或输入 provider")
		}
		skipProvider = true
	} else {
		_, exists := config.ModelProviders[provider]
		if !exists && baseURL == "" {
			if runtimeChanged && (apiKeyAction == "" || apiKeyAction == "keep") {
				skipProvider = true
			} else {
				return nil, fmt.Errorf("provider %q 不存在，Base URL 不能为空", provider)
			}
		}
	}

	if !skipProvider {
		updated, err = mergeCodexProviderConfig(config, updated, provider, baseURL, setActive, willHaveAPIKey)
		if err != nil {
			return nil, err
		}
	}
	if runtimeChanged {
		updated, err = mergeCodexRuntimeSettings(updated, currentRuntime, *runtime)
		if err != nil {
			return nil, err
		}
	}
	return updated, nil
}

func mergeCodexProviderConfig(config codexConfigDocument, raw []byte, provider, baseURL string, setActive, willHaveAPIKey bool) ([]byte, error) {
	existing, exists := config.ModelProviders[provider]
	if !exists && baseURL == "" {
		return nil, fmt.Errorf("provider %q 不存在，Base URL 不能为空", provider)
	}

	updated := raw
	var err error
	if setActive && strings.TrimSpace(config.ModelProvider) != provider {
		if updated, err = editCodexString(updated, []string{"model_provider"}, &provider); err != nil {
			return nil, err
		}
	}

	if !exists {
		name := provider
		if updated, err = editCodexString(updated, []string{"model_providers", provider, "name"}, &name); err != nil {
			return nil, err
		}
		if updated, err = editCodexString(updated, []string{"model_providers", provider, "base_url"}, &baseURL); err != nil {
			return nil, err
		}
		wireAPI := codexDefaultWireAPI
		if updated, err = editCodexString(updated, []string{"model_providers", provider, "wire_api"}, &wireAPI); err != nil {
			return nil, err
		}
		requiresAuth := true
		if updated, err = editCodexBool(updated, []string{"model_providers", provider, "requires_openai_auth"}, &requiresAuth); err != nil {
			return nil, err
		}
		return updated, nil
	}

	if strings.TrimSpace(existing.Name) == "" {
		name := provider
		if updated, err = editCodexString(updated, []string{"model_providers", provider, "name"}, &name); err != nil {
			return nil, err
		}
	}
	if updated, err = mergeCodexProviderBaseURL(updated, provider, baseURL); err != nil {
		return nil, err
	}
	if existing.RequiresOpenAIAuth == nil && !existing.hasAlternativeAuth() && willHaveAPIKey && baseURL != "" {
		requiresAuth := true
		if updated, err = editCodexBool(updated, []string{"model_providers", provider, "requires_openai_auth"}, &requiresAuth); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

func mergeCodexRuntimeSettings(raw []byte, current, next CodexRuntimeSettings) ([]byte, error) {
	updated := raw
	var err error
	if next.DaemonAutoStart != current.DaemonAutoStart {
		value := next.DaemonAutoStart
		if updated, err = editCodexBool(updated, []string{"features", "daemon_auto_start"}, &value); err != nil {
			return nil, err
		}
	}
	if next.StatsigGates != current.StatsigGates {
		value := next.StatsigGates
		if updated, err = editCodexBool(updated, []string{"features", "statsig_gates"}, &value); err != nil {
			return nil, err
		}
	}
	if next.AnalyticsEnabled != current.AnalyticsEnabled {
		value := next.AnalyticsEnabled
		if updated, err = editCodexBool(updated, []string{"analytics", "enabled"}, &value); err != nil {
			return nil, err
		}
	}
	if next.FeedbackEnabled != current.FeedbackEnabled {
		value := next.FeedbackEnabled
		if updated, err = editCodexBool(updated, []string{"feedback", "enabled"}, &value); err != nil {
			return nil, err
		}
	}
	if next.UpdateCheckEnabled != current.UpdateCheckEnabled {
		value := next.UpdateCheckEnabled
		if updated, err = editCodexBool(updated, []string{"check_for_update_on_startup"}, &value); err != nil {
			return nil, err
		}
		if updated, err = editCodexBool(updated, []string{"features", "in_app_updates"}, &value); err != nil {
			return nil, err
		}
	}
	if next.OtelEnabled != current.OtelEnabled {
		if !next.OtelEnabled {
			none := "none"
			logPrompt := false
			for _, key := range []string{"exporter", "trace_exporter", "metrics_exporter"} {
				if updated, err = editCodexString(updated, []string{"otel", key}, &none); err != nil {
					return nil, err
				}
			}
			if updated, err = editCodexBool(updated, []string{"otel", "log_user_prompt"}, &logPrompt); err != nil {
				return nil, err
			}
		} else {
			for _, key := range []string{"exporter", "trace_exporter", "metrics_exporter"} {
				if updated, err = editCodexString(updated, []string{"otel", key}, nil); err != nil {
					return nil, err
				}
			}
			if updated, err = editCodexBool(updated, []string{"otel", "log_user_prompt"}, nil); err != nil {
				return nil, err
			}
		}
	}
	return updated, nil
}

func mergeCodexProviderBaseURL(raw []byte, provider, baseURL string) ([]byte, error) {
	var value *string
	if baseURL != "" {
		value = &baseURL
	}
	return editCodexString(raw, []string{"model_providers", provider, "base_url"}, value)
}

func isTOMLTableHeader(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, "]")
}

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
