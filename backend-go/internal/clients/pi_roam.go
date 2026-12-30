package clients

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/clients/pimodels"
	"insistanan/api-proxy/internal/clients/piroam"
	"insistanan/api-proxy/internal/infra/utils"
)

// PiRoamAPI 聚合 Pi Roam 多实例配置管理的互斥锁与配置存储。
type PiRoamAPI struct {
	mu    sync.Mutex
	store *piroam.Store
}

// NewPiRoamAPI 创建 Pi Roam 配置管理 API。
func NewPiRoamAPI() (*PiRoamAPI, error) {
	backupDir, err := piroam.DefaultBackupDir()
	if err != nil {
		return nil, fmt.Errorf("解析 Pi Roam 备份目录失败: %w", err)
	}
	return &PiRoamAPI{store: piroam.NewStore(backupDir)}, nil
}

// Status 返回共享配置目录与实例列表状态。
func (p *PiRoamAPI) Status() (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return piroam.InspectStatus()
}

type piRoamProviderResponse struct {
	ID             string                     `json:"id"`
	Name           string                     `json:"name,omitempty"`
	API            string                     `json:"api,omitempty"`
	BaseURL        string                     `json:"baseUrl,omitempty"`
	OAuth          string                     `json:"oauth,omitempty"`
	AuthHeader     *bool                      `json:"authHeader,omitempty"`
	Headers        map[string]string          `json:"headers,omitempty"`
	Compat         map[string]interface{}     `json:"compat,omitempty"`
	Models         []piroam.ModelConfig       `json:"models,omitempty"`
	ModelOverrides map[string]json.RawMessage `json:"modelOverrides,omitempty"`
	HasOAuth       bool                       `json:"hasOAuth"`
	APIKeyMasked   string                     `json:"apiKeyMasked"`
	APIKeyPresent  bool                       `json:"apiKeyPresent"`
}

func piRoamProviderView(id string, provider piroam.ProviderConfig) piRoamProviderResponse {
	models := make([]piroam.ModelConfig, 0, len(provider.Models))
	for _, model := range provider.Models {
		model.Extra = nil
		models = append(models, model)
	}
	keyPresent := provider.APIKey != ""
	keyMasked := ""
	if keyPresent {
		if pimodels.IsReference(provider.APIKey) {
			keyMasked = "（引用配置）"
		} else {
			keyMasked = piagent.MaskSecret(provider.APIKey)
		}
	}
	return piRoamProviderResponse{
		ID:             id,
		Name:           provider.Name,
		API:            provider.API,
		BaseURL:        provider.BaseURL,
		OAuth:          provider.OAuth,
		AuthHeader:     provider.AuthHeader,
		Headers:        provider.Headers,
		Compat:         provider.Compat,
		Models:         models,
		ModelOverrides: sanitizedModelOverrides(provider.ModelOverrides),
		HasOAuth:       provider.OAuth != "",
		APIKeyMasked:   keyMasked,
		APIKeyPresent:  keyPresent,
	}
}

// sanitizedModelOverrides 移除覆盖项中的凭据字段，避免历史配置中的敏感值经管理接口回显。
func sanitizedModelOverrides(overrides map[string]json.RawMessage) map[string]json.RawMessage {
	if len(overrides) == 0 {
		return nil
	}
	result := make(map[string]json.RawMessage, len(overrides))
	for name, raw := range overrides {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			result[name] = raw
			continue
		}
		delete(fields, "apiKey")
		delete(fields, "oauth")
		encoded, err := json.Marshal(fields)
		if err != nil {
			result[name] = raw
			continue
		}
		result[name] = encoded
	}
	return result
}

// ListProviders 返回实例的 provider 列表（含脱敏的凭据状态）。
func (p *PiRoamAPI) ListProviders(instance string) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !piroam.ValidInstance(instance) {
		return nil, invalidClientInput(fmt.Errorf("实例名无效: %q", instance))
	}
	providers, root, raw, exists, err := p.store.ReadProviders(instance)
	if err != nil {
		return nil, err
	}
	ids := slices.Sorted(maps.Keys(providers))
	response := make([]piRoamProviderResponse, 0, len(ids))
	for _, id := range ids {
		response = append(response, piRoamProviderView(id, providers[id]))
	}
	return map[string]any{
		"instance":  instance,
		"revision":  piroam.RevisionOfRaw(raw),
		"providers": response,
		"rawExists": exists && len(root) > 0,
	}, nil
}

// GetProvider 返回实例内单个 provider 详情。
func (p *PiRoamAPI) GetProvider(instance, id string) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !piroam.ValidInstance(instance) {
		return nil, invalidClientInput(fmt.Errorf("实例名无效: %q", instance))
	}
	providers, _, raw, _, err := p.store.ReadProviders(instance)
	if err != nil {
		return nil, err
	}
	provider, exists := providers[id]
	if !exists {
		return nil, operationFailure("missing", "provider 不存在", "")
	}
	return map[string]any{
		"revision": piroam.RevisionOfRaw(raw),
		"provider": piRoamProviderView(id, provider),
	}, nil
}

type CreatePiRoamProviderRequest struct {
	ID       string                `json:"id"`
	Revision string                `json:"revision"`
	Provider piroam.ProviderConfig `json:"provider"`
}

type UpdatePiRoamProviderRequest struct {
	Revision string                `json:"revision"`
	Provider piroam.ProviderConfig `json:"provider"`
}

type DeletePiRoamProviderRequest struct {
	Revision string `json:"revision"`
}

type ValidatePiRoamProviderRequest struct {
	ID       string                `json:"id"`
	Provider piroam.ProviderConfig `json:"provider"`
}

func validateRoamInstance(instance string) error {
	if !piroam.ValidInstance(instance) {
		return invalidClientInput(fmt.Errorf("实例名无效: %q", instance))
	}
	return nil
}

func (p *PiRoamAPI) CreateProvider(ctx context.Context, instance string, req CreatePiRoamProviderRequest) (any, error) {
	if err := validateRoamInstance(instance); err != nil {
		return nil, err
	}
	id := piroam.NormalizeID(req.ID)
	if err := piroam.ValidateProvider(id, req.Provider); err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	return p.mutateProviders(ctx, instance, req.Revision, func(providers map[string]piroam.ProviderConfig) error {
		if _, exists := providers[id]; exists {
			return operationFailure("conflict", fmt.Sprintf("provider 已存在: %s", id), "provider_exists")
		}
		providers[id] = req.Provider
		return nil
	})
}

func (p *PiRoamAPI) UpdateProvider(ctx context.Context, instance, id string, req UpdatePiRoamProviderRequest) (any, error) {
	return p.mutateProviders(ctx, instance, req.Revision, func(providers map[string]piroam.ProviderConfig) error {
		current, exists := providers[id]
		if !exists {
			return operationFailure("missing", "provider 不存在", "")
		}
		merged := piroam.MergeProviderUpdate(current, req.Provider)
		if err := piroam.ValidateProvider(id, merged); err != nil {
			return operationFailure("invalid", err.Error(), "")
		}
		providers[id] = merged
		return nil
	})
}

func (p *PiRoamAPI) DeleteProvider(ctx context.Context, instance, id string, req DeletePiRoamProviderRequest) (any, error) {
	return p.mutateProviders(ctx, instance, req.Revision, func(providers map[string]piroam.ProviderConfig) error {
		if _, exists := providers[id]; !exists {
			return operationFailure("missing", "provider 不存在", "")
		}
		delete(providers, id)
		return nil
	})
}

func (p *PiRoamAPI) mutateProviders(ctx context.Context, instance, revision string, mutate func(map[string]piroam.ProviderConfig) error) (any, error) {
	if err := validateRoamInstance(instance); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	release, err := p.store.LockAndCheck(ctx, instance)
	if err != nil {
		return nil, err
	}
	defer release()
	_, newRevision, err := p.store.MutateProviders(instance, revision, mutate)
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "revision": newRevision}, nil
}

// ValidateProvider 只校验 provider 配置，不落盘。
func (p *PiRoamAPI) ValidateProvider(instance string, req ValidatePiRoamProviderRequest) (any, error) {
	if !piroam.ValidInstance(instance) {
		return nil, invalidClientInput(fmt.Errorf("实例名无效: %q", instance))
	}
	id := piroam.NormalizeID(req.ID)
	if err := piroam.ValidateProvider(id, req.Provider); err != nil {
		return map[string]any{"valid": false, "errors": []string{err.Error()}}, nil
	}
	return map[string]any{"valid": true, "errors": []string{}}, nil
}

type PiRoamProbeRequest struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	API     string `json:"api"`
}

func (p *PiRoamAPI) readProbeTarget(instance, id string, req PiRoamProbeRequest) (PiRoamProbeRequest, *piroam.ProviderConfig, error) {
	if !piroam.ValidInstance(instance) {
		return req, nil, invalidClientInput(fmt.Errorf("实例名无效: %q", instance))
	}
	providers, _, _, _, err := p.store.ReadProviders(instance)
	if err != nil {
		return req, nil, err
	}
	provider, exists := providers[id]
	if !exists {
		return req, nil, operationFailure("missing", "provider 不存在", "")
	}
	req.BaseURL = strings.TrimSpace(req.BaseURL)
	if req.BaseURL == "" {
		req.BaseURL = strings.TrimSpace(provider.BaseURL)
	}
	if req.BaseURL == "" {
		return req, nil, invalidClientInput(errors.New("缺少 Base URL"))
	}
	return req, &provider, nil
}

// TestProvider 对实例内 provider 执行连通性测试（不执行 shell 密钥命令）。
func (p *PiRoamAPI) TestProvider(ctx context.Context, instance, id string, req PiRoamProbeRequest) (any, error) {
	req, provider, err := p.readProbeTarget(instance, id, req)
	if err != nil {
		return nil, err
	}
	apiKey, err := resolveRoamProbeKey(req.APIKey, *provider)
	if err != nil {
		return nil, invalidClientInput(err)
	}
	if req.API != "" {
		provider.API = strings.TrimSpace(req.API)
	}
	start := time.Now()
	statusCode, err := sendRoamConnectivity(ctx, req.BaseURL, apiKey, *provider)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return map[string]any{"success": false, "latencyMs": latencyMs, "error": err.Error()}, nil
	}
	response := map[string]any{"success": true, "latencyMs": latencyMs, "statusCode": statusCode}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		response["success"] = false
		response["error"] = fmt.Sprintf("目标可达但鉴权失败（HTTP %d）", statusCode)
	}
	return response, nil
}

// DiscoverModels 从 provider 的 baseUrl 探测可用模型候选，不自动保存。
func (p *PiRoamAPI) DiscoverModels(ctx context.Context, instance, id string, req PiRoamProbeRequest) (any, error) {
	req, provider, err := p.readProbeTarget(instance, id, req)
	if err != nil {
		return nil, err
	}
	protocol := strings.TrimSpace(req.API)
	if protocol == "" {
		protocol = provider.API
	}
	if protocol != "" && protocol != "openai-completions" && protocol != "openai-responses" {
		return nil, operationFailure("invalid", "当前仅支持 OpenAI 兼容协议的模型发现", "")
	}
	apiKey, err := resolveRoamProbeKey(req.APIKey, *provider)
	if err != nil {
		return nil, invalidClientInput(err)
	}
	provider.API = protocol
	models, method, err := probeRoamOpenAIModels(ctx, req.BaseURL, apiKey, *provider)
	if err != nil {
		return nil, operationFailure("remote", fmt.Sprintf("模型探测失败: %v", err), "")
	}
	return map[string]any{"success": true, "models": models, "method": method}, nil
}

// resolveRoamProbeKey 解析文件层密钥引用；app 传入的临时凭据按字面值使用。
func resolveRoamProbeKey(supplied string, provider piroam.ProviderConfig) (string, error) {
	if supplied != "" {
		return supplied, nil
	}
	if strings.TrimSpace(provider.APIKey) == "" {
		if provider.OAuth != "" {
			return "", errors.New("该供应商使用 OAuth，请提供临时凭据后再探测")
		}
		return "", nil
	}
	return resolveRoamConfigValue(provider.APIKey)
}

// resolveRoamConfigValue 按 Pi 语法解析模板引用；探测不执行 shell 命令。
func resolveRoamConfigValue(value string) (string, error) {
	if strings.HasPrefix(value, "!") {
		return "", errors.New("探测不执行密钥命令，请显式提供临时凭据")
	}
	parsed := pimodels.ParseConfigValue(value)
	var builder strings.Builder
	for _, part := range parsed.Parts {
		if part.Variable == "" {
			builder.WriteString(part.Literal)
			continue
		}
		resolved, exists := os.LookupEnv(part.Variable)
		if !exists || resolved == "" {
			return "", fmt.Errorf("探测所需环境变量未设置: %s", part.Variable)
		}
		builder.WriteString(resolved)
	}
	return builder.String(), nil
}

func probeRoamOpenAIModels(ctx context.Context, baseURL, apiKey string, provider piroam.ProviderConfig) ([]string, string, error) {
	modelURL, err := appendURLPath(baseURL, "/models")
	if err != nil {
		return nil, "", err
	}
	response, err := sendRoamProbe(ctx, modelURL, apiKey, provider, true)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	body, err := utils.ReadAllWithLimit(response.Body, response.ContentLength, 1<<20)
	if err != nil {
		return nil, "", err
	}
	if len(body) > 1<<20 {
		return nil, "", errors.New("模型列表响应超过 1 MB")
	}
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("上游返回 HTTP %d", response.StatusCode)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "", fmt.Errorf("响应不是 OpenAI /models 格式: %w", err)
	}
	models := make([]string, 0, len(payload.Data))
	for _, entry := range payload.Data {
		id := strings.TrimSpace(entry.ID)
		if id != "" {
			models = append(models, id)
		}
	}
	sort.Strings(models)
	models = slices.Compact(models)
	if len(models) == 0 {
		return nil, "", errors.New("上游未返回任何模型")
	}
	return models, "openai-completions", nil
}

func sendRoamConnectivity(ctx context.Context, baseURL, apiKey string, provider piroam.ProviderConfig) (int, error) {
	response, err := sendRoamProbe(ctx, baseURL, apiKey, provider, false)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10)); err != nil {
		return 0, err
	}
	return response.StatusCode, nil
}

func sendRoamProbe(ctx context.Context, target, apiKey string, provider piroam.ProviderConfig, acceptJSON bool) (*http.Response, error) {
	endpoint, err := validateOutboundURL(target)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if err := applyRoamProbeIdentity(request, provider, apiKey); err != nil {
		return nil, err
	}
	if acceptJSON {
		request.Header.Set("Accept", "application/json")
	}
	return piAgentHTTPClient().Do(request)
}

func applyRoamProbeIdentity(request *http.Request, provider piroam.ProviderConfig, apiKey string) error {
	if apiKey != "" && (provider.AuthHeader == nil || *provider.AuthHeader) {
		switch provider.API {
		case "anthropic-messages":
			request.Header.Set("x-api-key", apiKey)
			request.Header.Set("anthropic-version", "2023-06-01")
		case "google-generative-ai", "gemini-generate-content":
			request.Header.Set("x-goog-api-key", apiKey)
		default:
			request.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}
	for name, value := range provider.Headers {
		resolved, err := resolveRoamConfigValue(value)
		if err != nil {
			return fmt.Errorf("请求头 %s: %w", name, err)
		}
		request.Header.Set(name, resolved)
	}
	return nil
}
