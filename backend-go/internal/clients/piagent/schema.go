package piagent

import (
	"fmt"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/clients/pimodels"
)

// pi-agent 配置文件的可编辑字段集合（保留其他未知字段）。
const KeyProvider = pimodels.KeyProvider

// ModelCost 是 pi-agent models.json 中模型的百万 token 费用（美元）。
type ModelCost = pimodels.ModelCost

// ModelConfig 是 pi-agent models.json 中 provider 下单个模型的编辑视图。
type ModelConfig = pimodels.ModelConfig

// ProviderConfig 是 pi-agent models.json 中单个 provider 的编辑视图。
type ProviderConfig = pimodels.ProviderConfig

// isValidAPIProtocol 校验 pi-agent 支持的 API 协议名。
func isValidAPIProtocol(api string) bool {
	return slices.Contains([]string{"anthropic-messages", "openai-completions", "openai-responses", "google-generative-ai"}, api)
}

// IsValidThinkingLevel 校验 pi-agent 支持的思考等级。
// 完整档位：off / minimal / low / medium / high / xhigh / max。
func IsValidThinkingLevel(level string) bool {
	return slices.Contains(ThinkingLevels, level)
}

// NormalizeID 规范 provider ID：去空格、去首尾斜杠。
func NormalizeID(id string) string {
	return pimodels.NormalizeID(id)
}

// MergeProviderUpdate 将编辑结果合并到现有 provider，保留未知字段和未重新填写的密钥。
func MergeProviderUpdate(existing, updated ProviderConfig) ProviderConfig {
	return pimodels.MergeProviderUpdate(existing, updated)
}

// ValidateProvider 校验 provider 配置完整性。
func ValidateProvider(id string, provider ProviderConfig) error {
	if NormalizeID(id) == "" {
		return fmt.Errorf("provider ID 不能为空")
	}
	if strings.ContainsAny(id, `/\\`) {
		return fmt.Errorf("provider ID 不能包含路径分隔符")
	}
	if provider.API != "" && !isValidAPIProtocol(provider.API) {
		return fmt.Errorf("provider %s 的 API 协议无效: %s", id, provider.API)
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
		if model.API != "" && !isValidAPIProtocol(model.API) {
			return fmt.Errorf("provider %s 的模型 %s API 协议无效: %s", id, modelID, model.API)
		}
		if (model.ContextWindow != nil && *model.ContextWindow < 0) || (model.MaxTokens != nil && *model.MaxTokens < 0) {
			return fmt.Errorf("provider %s 的模型 %s token 限制不能为负数", id, modelID)
		}
		if model.Cost != nil && (model.Cost.Input < 0 || model.Cost.Output < 0 || model.Cost.CacheRead < 0 || model.Cost.CacheWrite < 0) {
			return fmt.Errorf("provider %s 的模型 %s 费用不能为负数", id, modelID)
		}
		seenModels[modelID] = struct{}{}
	}
	return nil
}
