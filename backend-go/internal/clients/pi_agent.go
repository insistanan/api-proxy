package clients

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/clients/piagent"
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

type piAgentProviderResponse struct {
	ID             string                     `json:"id"`
	Name           string                     `json:"name,omitempty"`
	API            string                     `json:"api,omitempty"`
	BaseURL        string                     `json:"baseUrl,omitempty"`
	AuthHeader     *bool                      `json:"authHeader,omitempty"`
	Headers        map[string]string          `json:"headers,omitempty"`
	Compat         map[string]interface{}     `json:"compat,omitempty"`
	Models         []piagent.ModelConfig      `json:"models,omitempty"`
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

type ValidatePiAgentProviderRequest struct {
	ID       string                 `json:"id"`
	Provider piagent.ProviderConfig `json:"provider"`
}

func (p *PiAgentAPI) CreateProvider(ctx context.Context, req CreatePiAgentProviderRequest) (any, error) {
	id := piagent.NormalizeID(req.ID)
	if err := piagent.ValidateProvider(id, req.Provider); err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	return p.mutateProviders(ctx, req.Revision, func(providers map[string]piagent.ProviderConfig, raw []byte) error {
		if req.Revision != "" && piagent.SHA256Hex(raw) != req.Revision {
			return piagent.ErrRevisionMismatch
		}
		if _, exists := providers[id]; exists {
			return operationFailure("conflict", fmt.Sprintf("provider 已存在: %s", id), "provider_exists")
		}
		providers[id] = req.Provider
		return nil
	})
}

func (p *PiAgentAPI) UpdateProvider(ctx context.Context, id string, req UpdatePiAgentProviderRequest) (any, error) {
	if err := piagent.ValidateProvider(id, req.Provider); err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	return p.mutateProviders(ctx, req.Revision, func(providers map[string]piagent.ProviderConfig, _ []byte) error {
		current, exists := providers[id]
		if !exists {
			return operationFailure("missing", "provider 不存在", "")
		}
		providers[id] = piagent.MergeProviderUpdate(current, req.Provider)
		return nil
	})
}

func (p *PiAgentAPI) DeleteProvider(ctx context.Context, id string, req DeletePiAgentProviderRequest) (any, error) {
	return p.mutateProviders(ctx, req.Revision, func(providers map[string]piagent.ProviderConfig, _ []byte) error {
		if _, exists := providers[id]; !exists {
			return operationFailure("missing", "provider 不存在", "")
		}
		reason, err := p.defaultProviderConflict(id)
		if err != nil {
			return err
		}
		if reason != "" {
			return operationFailure("conflict", reason, "provider_in_use")
		}
		delete(providers, id)
		return nil
	})
}

func (p *PiAgentAPI) mutateProviders(ctx context.Context, revision string, mutate func(map[string]piagent.ProviderConfig, []byte) error) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	release, err := p.store.LockAndCheck(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	result, err := p.store.MutateProviders(revision, mutate)
	if err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "revision": result.Revision}, nil
}

// defaultProviderConflict 检查 provider 是否被 settings.json 默认模型引用。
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

// credentialInfo 读取 auth.json 的脱敏凭据状态，key 为 provider ID。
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
	models := make([]piagent.ModelConfig, 0, len(provider.Models))
	for _, model := range provider.Models {
		// 未知模型字段仅供原文件往返保留，管理响应保持显式公开字段的边界。
		model.Extra = nil
		models = append(models, model)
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
