package piroam

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/clients/pimodels"
)

// ModelCost 是 Pi Roam models.json 中模型的百万 token 费用（美元）。
type ModelCost = pimodels.ModelCost

// ModelConfig 是 Pi Roam models.json 中 provider 下单个模型的编辑视图。
type ModelConfig = pimodels.ModelConfig

// ProviderConfig 是 Pi Roam models.json 中单个 provider 的编辑视图。
type ProviderConfig = pimodels.ProviderConfig

// KeyProvider 是 models.json 根节点下供应商映射的字段名。
const KeyProvider = pimodels.KeyProvider

// compatibleAPIs 是 Pi Roam 兼容端点支持的 API 协议白名单。
var compatibleAPIs = []string{
	"openai-completions",
	"openai-responses",
	"anthropic-messages",
	"google-generative-ai",
	"mistral-conversations",
}

// NormalizeID 规范 provider ID：去空格、去首尾斜杠。
func NormalizeID(id string) string {
	return pimodels.NormalizeID(id)
}

// MergeProviderUpdate 将编辑结果合并到现有 provider，保留未知字段和未重新填写的密钥。
func MergeProviderUpdate(existing, updated ProviderConfig) ProviderConfig {
	return pimodels.MergeProviderUpdate(existing, updated)
}

// IsReference 判断配置值是否引用命令或环境变量。
func IsReference(text string) bool {
	return pimodels.IsReference(text)
}

// ValidProviderName 判断供应商名是否合法。
func ValidProviderName(name string) bool {
	return pimodels.ValidProviderName(name)
}

func isCompatibleAPI(api string) bool {
	return slices.Contains(compatibleAPIs, api)
}

func isHTTPAddress(address string) bool {
	parsed, err := url.Parse(address)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func hasCredentialField(extra map[string]json.RawMessage) bool {
	_, hasKey := extra["apiKey"]
	_, hasOAuth := extra["oauth"]
	return hasKey || hasOAuth
}

func checkHeaders(where string, headers map[string]string, allowReferences bool) error {
	for name, value := range headers {
		if !allowReferences && pimodels.IsReference(value) {
			return fmt.Errorf("%s 的请求头 %s 不能引用命令或环境变量", where, name)
		}
	}
	return nil
}

// ValidateProvider 按 Pi Roam 兼容端点规则校验 provider 配置。
func ValidateProvider(id string, provider ProviderConfig) error {
	if !pimodels.ValidProviderName(id) {
		return fmt.Errorf("provider 名无效：长度需为 1–200 字符且不含控制字符")
	}
	if provider.Name != "" && !pimodels.ValidProviderName(provider.Name) {
		return fmt.Errorf("provider %s 的名称无效：长度需为 1–200 字符且不含控制字符", id)
	}
	if provider.OAuth != "" && provider.OAuth != "radius" {
		return fmt.Errorf("provider %s 的 oauth 仅支持 radius", id)
	}
	if _, exists := provider.Extra["oauth"]; exists {
		return fmt.Errorf("provider %s 的 oauth 仅支持字符串 radius", id)
	}
	if provider.BaseURL != "" && !isHTTPAddress(provider.BaseURL) {
		return fmt.Errorf("provider %s 的 baseUrl 必须是 http 或 https 地址", id)
	}
	if provider.API != "" && !isCompatibleAPI(provider.API) {
		return fmt.Errorf("provider %s 的 API 协议无效: %s", id, provider.API)
	}
	if len(provider.Models) == 0 {
		return fmt.Errorf("provider %s 至少需要一个模型", id)
	}
	seenModels := make(map[string]struct{}, len(provider.Models))
	for _, model := range provider.Models {
		modelID := strings.TrimSpace(model.ID)
		if modelID == "" {
			return fmt.Errorf("provider %s 存在空模型 ID", id)
		}
		if _, exists := seenModels[modelID]; exists {
			return fmt.Errorf("provider %s 的模型 ID 重复: %s", id, modelID)
		}
		seenModels[modelID] = struct{}{}
		if hasCredentialField(model.Extra) {
			return fmt.Errorf("provider %s 的模型 %s 不能包含 apiKey 或 oauth", id, modelID)
		}
		api := model.API
		if api == "" {
			api = provider.API
		}
		if api == "" || !isCompatibleAPI(api) {
			return fmt.Errorf("provider %s 的模型 %s 缺少有效 API 协议", id, modelID)
		}
		if model.BaseURL != "" && !isHTTPAddress(model.BaseURL) {
			return fmt.Errorf("provider %s 的模型 %s 的 baseUrl 必须是 http 或 https 地址", id, modelID)
		}
		if model.BaseURL == "" && provider.BaseURL == "" {
			return fmt.Errorf("provider %s 的模型 %s 缺少 baseUrl", id, modelID)
		}
		if model.ContextWindow != nil && *model.ContextWindow <= 0 {
			return fmt.Errorf("provider %s 的模型 %s contextWindow 必须大于 0", id, modelID)
		}
		if model.MaxTokens != nil && *model.MaxTokens <= 0 {
			return fmt.Errorf("provider %s 的模型 %s maxTokens 必须大于 0", id, modelID)
		}
		if model.Cost != nil && (model.Cost.Input < 0 || model.Cost.Output < 0 || model.Cost.CacheRead < 0 || model.Cost.CacheWrite < 0) {
			return fmt.Errorf("provider %s 的模型 %s 费用不能为负数", id, modelID)
		}
		if err := checkHeaders(fmt.Sprintf("provider %s 的模型 %s", id, modelID), model.Headers, false); err != nil {
			return err
		}
	}
	for name, raw := range provider.ModelOverrides {
		where := fmt.Sprintf("provider %s 的模型覆盖 %s", id, name)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return fmt.Errorf("%s 必须是对象", where)
		}
		if hasCredentialField(fields) {
			return fmt.Errorf("%s 不能包含 apiKey 或 oauth", where)
		}
		var override ModelConfig
		if err := json.Unmarshal(raw, &override); err != nil {
			return fmt.Errorf("%s 字段无效: %w", where, err)
		}
		if override.ContextWindow != nil && *override.ContextWindow <= 0 {
			return fmt.Errorf("%s 的 contextWindow 必须大于 0", where)
		}
		if override.MaxTokens != nil && *override.MaxTokens <= 0 {
			return fmt.Errorf("%s 的 maxTokens 必须大于 0", where)
		}
		if override.Cost != nil && (override.Cost.Input < 0 || override.Cost.Output < 0 || override.Cost.CacheRead < 0 || override.Cost.CacheWrite < 0) {
			return fmt.Errorf("%s 的费用不能为负数", where)
		}
		if err := checkHeaders(where, override.Headers, false); err != nil {
			return err
		}
	}
	return nil
}
