package clients

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/clients/filetxn"
)

const codexAPIKeyField = "OPENAI_API_KEY"

var (
	codexSettingsMu sync.Mutex
	codexProviderID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

type CodexSettingsResponse struct {
	Revision             string              `json:"revision"`
	CatalogRevision      string              `json:"catalogRevision"`
	ConfigPath           string              `json:"configPath"`
	ConfigExists         bool                `json:"configExists"`
	AuthPath             string              `json:"authPath"`
	AuthExists           bool                `json:"authExists"`
	ModelsPath           string              `json:"modelsPath"`
	ModelsExists         bool                `json:"modelsExists"`
	ActiveProvider       string              `json:"activeProvider"`
	SelectedProvider     string              `json:"selectedProvider"`
	Providers            []CodexProviderView `json:"providers"`
	APIKeyMasked         string              `json:"apiKeyMasked"`
	APIKeyPresent        bool                `json:"apiKeyPresent"`
	Model                string              `json:"model"`
	ModelCatalogJSON     string              `json:"modelCatalogJson"`
	ModelReasoningEffort string              `json:"modelReasoningEffort"`
	ServiceTier          string              `json:"serviceTier"`
	CatalogModels        []CodexModelView    `json:"catalogModels"`
	BuiltinModels        []CodexModelView    `json:"builtinModels"`
	BuiltinUpdateCount   int                 `json:"builtinUpdateCount"`
	ModelsError          string              `json:"modelsError"`
	BuiltinError         string              `json:"builtinError"`
}

type CodexProviderView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
}

type SaveCodexSettingsRequest struct {
	Revision     string `json:"revision"`
	Provider     string `json:"provider"`
	BaseURL      string `json:"baseUrl"`
	APIKeyAction string `json:"apiKeyAction"`
	APIKey       string `json:"apiKey"`
}

type codexConfigDocument struct {
	Model                string                         `toml:"model"`
	ModelProvider        string                         `toml:"model_provider"`
	ModelCatalogJSON     string                         `toml:"model_catalog_json"`
	ModelReasoningEffort string                         `toml:"model_reasoning_effort"`
	ServiceTier          string                         `toml:"service_tier"`
	ModelProviders       map[string]codexProviderConfig `toml:"model_providers"`
}

type codexProviderConfig struct {
	Name    string `toml:"name"`
	BaseURL string `toml:"base_url"`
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
	var apiKey string
	if rawAPIKey, exists := auth[codexAPIKeyField]; exists {
		if err := json.Unmarshal(rawAPIKey, &apiKey); err != nil {
			apiKey = ""
		}
	}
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
		APIKeyMasked:         maskOpenCodeSecret(apiKey),
		APIKeyPresent:        strings.TrimSpace(apiKey) != "",
		Model:                strings.TrimSpace(config.Model),
		ModelCatalogJSON:     strings.TrimSpace(config.ModelCatalogJSON),
		ModelReasoningEffort: strings.TrimSpace(config.ModelReasoningEffort),
		ServiceTier:          strings.TrimSpace(config.ServiceTier),
		CatalogModels:        catalogModels,
		BuiltinModels:        builtinModels,
		BuiltinUpdateCount:   builtinUpdateCount,
		ModelsError:          modelsError,
		BuiltinError:         builtinError,
	}, nil
}

// SaveCodexSettings 只更新 auth.json 的密钥和所选 provider 的地址。
func SaveCodexSettings(req SaveCodexSettingsRequest) (string, string, error) {
	if err := validateCodexRequest(req); err != nil {
		return "", "", invalidClientInput(err)
	}
	return saveCodexConfiguration(req)
}

func resolveCodexPaths() (string, string, string, error) {
	configDir := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", "", err
		}
		configDir = filepath.Join(home, ".codex")
	}
	configDir, err := filepath.Abs(configDir)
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
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return codexConfigDocument{ModelProviders: map[string]codexProviderConfig{}}, nil, false, nil
	}
	if err != nil {
		return codexConfigDocument{}, nil, false, err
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
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]json.RawMessage{}, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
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
		return errors.New("请选择或输入 provider")
	}
	if !codexProviderID.MatchString(provider) {
		return errors.New("provider 仅支持字母、数字、下划线和连字符")
	}
	if req.APIKeyAction != "" && req.APIKeyAction != "keep" && req.APIKeyAction != "replace" && req.APIKeyAction != "remove" {
		return errors.New("API Key 操作无效")
	}
	if req.APIKeyAction == "replace" && strings.TrimSpace(req.APIKey) == "" {
		return errors.New("替换 API Key 时密钥不能为空")
	}
	return nil
}

func mergeCodexAPIKey(raw []byte, req SaveCodexSettingsRequest) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}\n")
	}
	var (
		updated []byte
		err     error
	)
	switch req.APIKeyAction {
	case "replace":
		updated, err = sjson.SetBytes(raw, codexAPIKeyField, strings.TrimSpace(req.APIKey))
	case "remove":
		updated, err = sjson.DeleteBytes(raw, codexAPIKeyField)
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

func mergeCodexProviderBaseURL(raw []byte, provider, baseURL string) ([]byte, error) {
	var value *string
	if baseURL != "" {
		value = &baseURL
	}
	return editCodexString(raw, []string{"model_providers", provider, "base_url"}, value)
}

func parseCodexProviderHeader(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "[[") {
		return "", false
	}
	var root map[string]interface{}
	if err := toml.Unmarshal([]byte(trimmed+"\n"), &root); err != nil {
		return "", false
	}
	providers, ok := root["model_providers"].(map[string]interface{})
	if !ok || len(providers) != 1 {
		return "", false
	}
	for name, value := range providers {
		table, ok := value.(map[string]interface{})
		if ok && len(table) == 0 {
			return name, true
		}
	}
	return "", false
}
func isTOMLTableHeader(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, "]")
}

func writeCodexFile(path string, previous, data []byte) error {
	return filetxn.Replace(path, previous, data, filepath.Dir(path), 0600)
}
