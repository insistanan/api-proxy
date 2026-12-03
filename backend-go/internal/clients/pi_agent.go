package clients

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/clients/piagent"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// PiAgentAPI 聚合 pi-agent 配置管理的互斥锁与配置存储，
// 由 main.go 构造并注入路由，替代包级全局状态。
type PiAgentAPI struct {
	mu    sync.Mutex
	store *piagent.Store
}

// NewPiAgentAPI 创建 pi-agent 配置管理 API。
// 备份目录在构造时显式解析，失败直接报错，不做静默兜底。
func NewPiAgentAPI() (*PiAgentAPI, error) {
	backupDir, err := piagent.DefaultBackupDir()
	if err != nil {
		return nil, fmt.Errorf("解析 pi-agent 备份目录失败: %w", err)
	}
	return &PiAgentAPI{store: piagent.NewStore(backupDir)}, nil
}

// ============== 状态 ==============

// GetPiAgentStatus 返回 pi-agent 配置目录及三个文件的存在、读写状态。
func (p *PiAgentAPI) Status() (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	status, err := piagent.InspectStatus()
	if err != nil {
		return nil, err
	}
	return status, nil
}

// ============== Provider CRUD ==============

type piAgentModelResponse struct {
	ID               string                 `json:"id"`
	Name             string                 `json:"name,omitempty"`
	API              string                 `json:"api,omitempty"`
	BaseURL          string                 `json:"baseUrl,omitempty"`
	Reasoning        *bool                  `json:"reasoning,omitempty"`
	ThinkingLevelMap map[string]*string     `json:"thinkingLevelMap,omitempty"`
	Input            []string               `json:"input,omitempty"`
	ContextWindow    *int64                 `json:"contextWindow,omitempty"`
	MaxTokens        *int64                 `json:"maxTokens,omitempty"`
	Cost             *piagent.ModelCost     `json:"cost,omitempty"`
	Headers          map[string]string      `json:"headers,omitempty"`
	Compat           map[string]interface{} `json:"compat,omitempty"`
}

type piAgentProviderResponse struct {
	ID             string                     `json:"id"`
	Name           string                     `json:"name,omitempty"`
	API            string                     `json:"api,omitempty"`
	BaseURL        string                     `json:"baseUrl,omitempty"`
	AuthHeader     *bool                      `json:"authHeader,omitempty"`
	Headers        map[string]string          `json:"headers,omitempty"`
	Compat         map[string]interface{}     `json:"compat,omitempty"`
	Models         []piAgentModelResponse     `json:"models,omitempty"`
	ModelOverrides map[string]json.RawMessage `json:"modelOverrides,omitempty"`
	HasOAuth       bool                       `json:"hasOAuth"`
	APIKeyMasked   string                     `json:"apiKeyMasked"`
	APIKeyPresent  bool                       `json:"apiKeyPresent"`
}

// ListPiAgentProviders 返回 provider 列表（含脱敏的凭据状态）。
func (p *PiAgentAPI) ListProviders() (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	providers, root, raw, _, err := store.ReadProviders()
	if err != nil {
		return nil, err
	}
	credentialInfo, err := p.credentialInfo()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(providers))
	for id := range providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	response := make([]piAgentProviderResponse, 0, len(ids))
	for _, id := range ids {
		response = append(response, piAgentProviderResponseView(id, providers[id], credentialInfo[id]))
	}
	return map[string]any{
		"revision":  sha256HexOrEmpty(raw),
		"providers": response,
		"rawExists": len(root) > 0,
	}, nil
}

// GetPiAgentProvider 返回单个 provider 详情。
func (p *PiAgentAPI) GetProvider(id string) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	providers, _, raw, _, err := store.ReadProviders()
	if err != nil {
		return nil, err
	}
	provider, exists := providers[id]
	if !exists {
		return nil, operationFailure("missing", "provider 不存在", "")
	}
	credentialInfo, err := p.credentialInfo()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"revision": sha256HexOrEmpty(raw),
		"provider": piAgentProviderResponseView(id, provider, credentialInfo[id]),
	}, nil
}

type CreatePiAgentProviderRequest struct {
	ID       string                 `json:"id"`
	Revision string                 `json:"revision"`
	Provider piagent.ProviderConfig `json:"provider"`
}

type UpdatePiAgentProviderRequest struct {
	Revision string                 `json:"revision"`
	Provider piagent.ProviderConfig `json:"provider"`
}

type DeletePiAgentProviderRequest struct {
	Revision string `json:"revision"`
}

// CreatePiAgentProvider 新增 provider。provider 对象中的 apiKey 和 apiKey 字段都会写入 models.json。
func (p *PiAgentAPI) CreateProvider(ctx context.Context, req CreatePiAgentProviderRequest) (any, error) {
	id := piagent.NormalizeID(req.ID)
	if err := piagent.ValidateProvider(id, req.Provider); err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	release, err := store.LockAndCheck(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	providers, _, raw, _, err := store.ReadProviders()
	if err != nil {
		return nil, err
	}
	if req.Revision != "" && piagent.SHA256Hex(raw) != req.Revision {
		return nil, piagent.ErrRevisionMismatch
	}
	if _, exists := providers[id]; exists {
		return nil, operationFailure("conflict", fmt.Sprintf("provider 已存在: %s", id), "provider_exists")
	}
	providers[id] = req.Provider
	result, err := store.SaveProviders(providers, req.Revision)
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "revision": result.Revision}, nil
}

// UpdatePiAgentProvider 更新单个 provider。provider.APIKey 写入 models.json。
func (p *PiAgentAPI) UpdateProvider(ctx context.Context, id string, req UpdatePiAgentProviderRequest) (any, error) {
	if err := piagent.ValidateProvider(id, req.Provider); err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	release, err := store.LockAndCheck(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	providers, _, _, _, err := store.ReadProviders()
	if err != nil {
		return nil, err
	}
	if _, exists := providers[id]; !exists {
		return nil, operationFailure("missing", "provider 不存在", "")
	}
	providers[id] = piagent.MergeProviderUpdate(providers[id], req.Provider)
	result, err := store.SaveProviders(providers, req.Revision)
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "revision": result.Revision}, nil
}

// DeletePiAgentProvider 删除 provider。被 settings.json 默认模型引用的 provider 返回明确冲突。
func (p *PiAgentAPI) DeleteProvider(ctx context.Context, id string, req DeletePiAgentProviderRequest) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	release, err := store.LockAndCheck(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	providers, _, _, _, err := store.ReadProviders()
	if err != nil {
		return nil, err
	}
	if _, exists := providers[id]; !exists {
		return nil, operationFailure("missing", "provider 不存在", "")
	}
	// 删除被默认模型引用的 provider 时返回明确冲突
	reason, conflictErr := p.defaultProviderConflict(id)
	if conflictErr != nil {
		return nil, conflictErr
	}
	if reason != "" {
		return nil, operationFailure("conflict", reason, "provider_in_use")
	}
	result, err := store.DeleteProvider(id, req.Revision)
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "revision": result.Revision}, nil
}

// piAgentDefaultProviderConflict 检查 provider 是否被 settings.json 默认模型引用。
func (p *PiAgentAPI) defaultProviderConflict(providerID string) (string, error) {
	store := p.store
	settings, _, _, _, err := store.ReadModelSettings()
	if err != nil {
		return "", err
	}
	defaultModel := strings.TrimSpace(settings.DefaultModel)
	if settings.DefaultProvider == providerID || defaultModel == providerID || strings.HasPrefix(defaultModel, providerID+"/") {
		return fmt.Sprintf("provider %s 是 settings.json 中的默认供应商，请先修改默认模型设置", providerID), nil
	}
	return "", nil
}

// ValidateProvider 只校验 provider 配置，不落盘。
func (p *PiAgentAPI) ValidateProvider(req ValidatePiAgentProviderRequest) (any, error) {
	id := piagent.NormalizeID(req.ID)
	if err := piagent.ValidateProvider(id, req.Provider); err != nil {
		return map[string]any{"valid": false, "errors": []string{err.Error()}}, nil
	}
	return map[string]any{"valid": true, "errors": []string{}}, nil
}

// ============== 模型发现与连通性测试 ==============

type PiAgentProbeRequest struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	API     string `json:"api"`
}

func (p *PiAgentAPI) readProbeTarget(id string, req PiAgentProbeRequest) (PiAgentProbeRequest, *piagent.ProviderConfig, error) {
	providers, _, _, _, err := p.store.ReadProviders()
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

func (p *PiAgentAPI) probeAPIKey(id, supplied string) (string, error) {
	if supplied != "" {
		return supplied, nil
	}
	return p.apiKeyFor(id)
}

// DiscoverModels 从 provider 的 baseUrl 探测可用模型候选，不自动保存。
func (p *PiAgentAPI) DiscoverModels(ctx context.Context, id string, req PiAgentProbeRequest) (any, error) {
	req, provider, err := p.readProbeTarget(id, req)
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
	apiKey, err := p.probeAPIKey(id, req.APIKey)
	if err != nil {
		return nil, err
	}
	provider.API = protocol
	models, method, err := probeOpenAIModels(ctx, req.BaseURL, apiKey, *provider)
	if err != nil {
		return nil, operationFailure("remote", fmt.Sprintf("模型探测失败: %v", err), "")
	}
	return map[string]any{"success": true, "models": models, "method": method}, nil
}

// TestProvider 对 provider 执行连通性测试（HTTP(S)，限制超时/重定向/响应大小）。
func (p *PiAgentAPI) TestProvider(ctx context.Context, id string, req PiAgentProbeRequest) (any, error) {
	req, provider, err := p.readProbeTarget(id, req)
	if err != nil {
		return nil, err
	}
	apiKey, err := p.probeAPIKey(id, req.APIKey)
	if err != nil {
		return nil, err
	}

	if req.API != "" {
		provider.API = strings.TrimSpace(req.API)
	}
	start := time.Now()
	statusCode, err := probeConnectivity(ctx, req.BaseURL, apiKey, *provider)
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

// probeOpenAIModels 请求 OpenAI 兼容的 /models 端点并返回模型 ID 列表。
func probeOpenAIModels(ctx context.Context, baseURL, apiKey string, provider piagent.ProviderConfig) ([]string, string, error) {
	modelURL, err := appendURLPath(baseURL, "/models")
	if err != nil {
		return nil, "", err
	}
	endpoint, err := validateOutboundURL(modelURL)
	if err != nil {
		return nil, "", err
	}
	client := piAgentHTTPClient()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	if err := applyPiProbeIdentity(request, provider, apiKey); err != nil {
		return nil, "", err
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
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
	seen := make(map[string]struct{}, len(payload.Data))
	for _, entry := range payload.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	sort.Strings(models)
	if len(models) == 0 {
		return nil, "", errors.New("上游未返回任何模型")
	}
	return models, "openai-completions", nil
}

// probeConnectivity 对 baseUrl 发起受限的 HTTP GET 连通性探测。
func probeConnectivity(ctx context.Context, baseURL, apiKey string, provider piagent.ProviderConfig) (int, error) {
	endpoint, err := validateOutboundURL(baseURL)
	if err != nil {
		return 0, err
	}
	client := piAgentHTTPClient()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	if err := applyPiProbeIdentity(request, provider, apiKey); err != nil {
		return 0, err
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10)); err != nil {
		return 0, err
	}
	return response.StatusCode, nil
}

// validateOutboundURL 校验出站地址仅允许 HTTP(S)，并拒绝云元数据地址（SSRF 防护）。
func validateOutboundURL(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("URL 无效: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("仅支持 http/https 地址")
	}
	if parsed.Hostname() == "" {
		return "", errors.New("地址缺少主机名")
	}
	if parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("地址不能包含用户信息或片段")
	}
	if ip := net.ParseIP(parsed.Hostname()); ip != nil && isBlockedMetadataAddress(ip) {
		return "", fmt.Errorf("禁止访问元数据地址")
	}
	return parsed.String(), nil
}

func appendURLPath(rawURL, suffix string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("URL 无效: %w", err)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + suffix
	return parsed.String(), nil
}

// isBlockedMetadataAddress 识别云元数据与链路本地地址。
func isBlockedMetadataAddress(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		// 169.254.0.0/16 链路本地（AWS/GCP/Azure 元数据 169.254.169.254）
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		// 阿里云元数据 100.100.100.200/201
		if ip4[0] == 100 && ip4[1] == 100 && ip4[2] == 100 && (ip4[3] == 200 || ip4[3] == 201) {
			return true
		}
		// 本地模型需要访问 localhost/局域网，不做拦截。
		return false
	}
	// fe80::/10 链路本地
	if ip.IsLinkLocalUnicast() {
		return true
	}
	// AWS IPv6 元数据 fd00:ec2::254
	if strings.EqualFold(ip.String(), "fd00:ec2::254") {
		return true
	}
	// 本地模型需要访问回环/局域网，不做拦截。
	return false
}

// piAgentHTTPClient 返回受限的 HTTP 客户端：短超时、限制重定向、不跟随代理。
func piAgentHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("解析探测目标失败: %w", err)
			}
			if len(addresses) == 0 {
				return nil, fmt.Errorf("目标没有可用地址")
			}
			for _, address := range addresses {
				if isBlockedMetadataAddress(address.IP) {
					return nil, fmt.Errorf("禁止访问元数据地址")
				}
			}
			var failures error
			for _, address := range addresses {
				dialer := net.Dialer{Timeout: 5 * time.Second}
				connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
				if err == nil {
					return connection, nil
				}
				failures = errors.Join(failures, err)
			}
			return nil, failures
		}},
	}
}

// 探测不执行客户端的 shell 密钥命令；环境引用显式解析，缺失时报错。
func piProbeValue(value string) (string, error) {
	if strings.HasPrefix(value, "!") {
		return "", fmt.Errorf("探测不执行密钥命令，请显式提供临时凭据")
	}
	if strings.HasPrefix(value, "{env:") && strings.HasSuffix(value, "}") {
		name := strings.TrimSuffix(strings.TrimPrefix(value, "{env:"), "}")
		resolved, exists := os.LookupEnv(name)
		if !exists {
			return "", fmt.Errorf("探测所需环境变量未设置: %s", name)
		}
		return resolved, nil
	}
	// pi-agent 也接受环境变量名作为值；存在时按实际环境解析。
	if resolved, exists := os.LookupEnv(value); exists {
		return resolved, nil
	}
	return value, nil
}

func applyPiProbeIdentity(request *http.Request, provider piagent.ProviderConfig, key string) error {
	key, err := piProbeValue(key)
	if err != nil {
		return err
	}
	if key != "" && (provider.AuthHeader == nil || *provider.AuthHeader) {
		switch provider.API {
		case "anthropic-messages":
			request.Header.Set("x-api-key", key)
			request.Header.Set("anthropic-version", "2023-06-01")
		case "google-generative-ai", "gemini-generate-content":
			request.Header.Set("x-goog-api-key", key)
		default:
			request.Header.Set("Authorization", "Bearer "+key)
		}
	}
	for name, value := range provider.Headers {
		resolved, err := piProbeValue(value)
		if err != nil {
			return fmt.Errorf("请求头 %s: %w", name, err)
		}
		request.Header.Set(name, resolved)
	}
	return nil
}

func (p *PiAgentAPI) apiKeyFor(providerID string) (string, error) {
	root, _, _, err := p.store.ReadRawAuth()
	if err != nil {
		return "", fmt.Errorf("读取探测凭据失败: %w", err)
	}
	if raw, exists := root[providerID]; exists {
		var credential struct {
			Type string `json:"type"`
			Key  string `json:"key"`
		}
		if err := json.Unmarshal(raw, &credential); err != nil {
			return "", fmt.Errorf("解析探测凭据失败: %w", err)
		}
		if credential.Type != "api_key" || credential.Key == "" {
			return "", fmt.Errorf("当前凭据不是可直接探测的 API Key，请提供临时凭据")
		}
		return piProbeValue(credential.Key)
	}
	providers, _, _, _, err := p.store.ReadProviders()
	if err != nil {
		return "", err
	}
	return piProbeValue(providers[providerID].APIKey)
}

// piAgentCredentialInfo 读取 auth.json 的脱敏凭据状态，key 为 provider ID。
func (p *PiAgentAPI) credentialInfo() (map[string]piagent.CredentialView, error) {
	store := p.store
	views, _, _, _, err := store.ReadCredentials()
	if err != nil {
		return nil, err
	}
	result := make(map[string]piagent.CredentialView, len(views))
	for _, view := range views {
		result[view.ID] = view
	}
	return result, nil
}

func sha256HexOrEmpty(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	return piagent.SHA256Hex(raw)
}

func piAgentProviderResponseView(id string, provider piagent.ProviderConfig, credential piagent.CredentialView) piAgentProviderResponse {
	models := make([]piAgentModelResponse, 0, len(provider.Models))
	for _, model := range provider.Models {
		models = append(models, piAgentModelResponse{
			ID:               model.ID,
			Name:             model.Name,
			API:              model.API,
			BaseURL:          model.BaseURL,
			Reasoning:        model.Reasoning,
			ThinkingLevelMap: model.ThinkingLevelMap,
			Input:            model.Input,
			ContextWindow:    model.ContextWindow,
			MaxTokens:        model.MaxTokens,
			Cost:             model.Cost,
			Headers:          model.Headers,
			Compat:           model.Compat,
		})
	}
	// 凭据状态：auth.json 优先，fallback 到 models.json 的 provider.apiKey
	keyMasked := credential.KeyMasked
	keyPresent := credential.KeyPresent
	if !keyPresent && provider.APIKey != "" {
		keyMasked = piagent.MaskSecret(provider.APIKey)
		keyPresent = true
	}
	return piAgentProviderResponse{
		ID:             id,
		Name:           provider.Name,
		API:            provider.API,
		BaseURL:        provider.BaseURL,
		AuthHeader:     provider.AuthHeader,
		Headers:        provider.Headers,
		Compat:         provider.Compat,
		Models:         models,
		ModelOverrides: provider.ModelOverrides,
		HasOAuth:       credential.HasOAuth,
		APIKeyMasked:   keyMasked,
		APIKeyPresent:  keyPresent,
	}
}

// ============== 默认模型设置 ==============

// GetPiAgentModelSettings 返回 settings.json 中的默认模型字段。
func (p *PiAgentAPI) GetModelSettings() (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	settings, _, raw, _, err := store.ReadModelSettings()
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": sha256HexOrEmpty(raw), "settings": settings}, nil
}

type UpdatePiAgentModelSettingsRequest struct {
	Revision string                    `json:"revision"`
	Settings piagent.ModelSettingsView `json:"settings"`
}

// UpdatePiAgentModelSettings 字段级更新默认模型设置。
func (p *PiAgentAPI) UpdateModelSettings(ctx context.Context, req UpdatePiAgentModelSettingsRequest) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	store := p.store
	release, err := store.LockAndCheck(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	result, err := store.UpdateModelSettings(req.Settings, req.Revision)
	if err != nil {
		if strings.Contains(err.Error(), "思考等级") {
			return nil, operationFailure("invalid", err.Error(), "")
		}
		return nil, err
	}
	return map[string]any{"success": true, "revision": result.Revision}, nil
}

type ValidatePiAgentProviderRequest struct {
	ID       string                 `json:"id"`
	Provider piagent.ProviderConfig `json:"provider"`
}
