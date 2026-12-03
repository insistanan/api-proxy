package conversion

import (
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"strings"
)

// ConversionSource 只向协议构建器提供已解析的渠道选项。
type ConversionSource interface{ ConversionOptions() *ConversionOptions }

// OptionsError 表示本地转换配置无效，不应计入上游渠道健康。
type OptionsError struct{ Message string }

func (e *OptionsError) Error() string { return e.Message }

// ConversionOptions 不包含调度、密钥列表、代理连接或持久化配置。
type ConversionOptions struct {
	ID, Name, BaseURL, ServiceType, DefaultModel                               string
	UseFullURL                                                                 bool
	ModelMapping                                                               map[string][]string
	IncludeHistoryThinking, DisablePromptCacheInjection, DisablePromptCacheKey bool
	RequireReasoningContent, ParseEmbeddedReasoning, EnablePreviousResponseID  bool
	StripThoughtSignature, InjectDummyThoughtSignature                         bool
	ReasoningOutputMode, ReasoningEffort                                       string
	Compatibility                                                              bool
	ClientIdentity                                                             string
	ResolveModel                                                               func(string) string
	Identity                                                                   func(string) upstreamcontrol.Identity
}

func (o *ConversionOptions) ConversionOptions() *ConversionOptions { return o }
func ConversionOptionsOf(source ConversionSource) *ConversionOptions {
	if source == nil {
		return nil
	}
	return source.ConversionOptions()
}
func (o *ConversionOptions) GetEffectiveBaseURL() string { return o.BaseURL }
func (o *ConversionOptions) ResolveClientIdentity() (bool, string) {
	return o.Compatibility, o.ClientIdentity
}
func (o *ConversionOptions) RequestIdentity(key string) upstreamcontrol.Identity {
	return o.Identity(key)
}
func ResolveConversionModel(model string, source ConversionSource) string {
	o := ConversionOptionsOf(source)
	if o == nil {
		return strings.TrimSpace(model)
	}
	return o.ResolveModel(model)
}
func ValidateConversionReasoning(source ConversionSource) error {
	o := ConversionOptionsOf(source)
	if o == nil {
		return nil
	}
	switch o.ReasoningOutputMode {
	case "", "preserve", "hide":
	default:
		return &OptionsError{Message: "reasoningOutputMode 必须是 preserve 或 hide"}
	}
	switch o.ReasoningEffort {
	case "", "inherit", "auto", "none", "low", "high", "xhigh", "max":
		return nil
	default:
		return &OptionsError{Message: "reasoningEffort 必须是 inherit、auto、none、low、high、xhigh 或 max"}
	}
}
