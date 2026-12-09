package llmgate

import (
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// ModelSelectionMode 避免多个布尔开关组合出互相覆盖的模型解析规则。
type ModelSelectionMode string

const (
	ModelChannelDefault ModelSelectionMode = ""         // 渠道默认模型优先，保留普通助手行为。
	ModelMapped         ModelSelectionMode = "mapped"   // 显式模型先按渠道映射解析；空值仍沿用渠道配置。
	ModelResolved       ModelSelectionMode = "resolved" // 已知实际模型，直接发送且校验渠道归属。
)

func resolveCallModel(prompt Prompt, upstream *config.UpstreamConfig) (string, bool) {
	switch prompt.ModelMode {
	case ModelChannelDefault:
		return internalCallModel(prompt.Model, upstream)
	case ModelMapped:
		if strings.TrimSpace(prompt.Model) == "" {
			return internalCallModel(prompt.Model, upstream)
		}
		// 仅覆盖默认模型，保留渠道映射；不复制与模型解析无关的配置。
		modelUpstream := *upstream
		modelUpstream.DefaultModel = ""
		model := strings.TrimSpace(config.ResolveUpstreamModel(prompt.Model, &modelUpstream))
		return model, model != ""
	case ModelResolved:
		model := strings.TrimSpace(prompt.Model)
		return model, model != ""
	default:
		return "", false
	}
}
