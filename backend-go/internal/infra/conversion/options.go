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

// ParsedExtraParam 保存预解析后的自定义参数和原始文本值，
// 消费前核对原值未变即可跳过重复校验、排序与 JSON 解析。
type ParsedExtraParam struct {
	Key      string
	RawValue string
	Value    any
}

// ConversionOptions 不包含调度、密钥列表、代理连接或持久化配置。
type ConversionOptions struct {
	ID, Name, BaseURL, ServiceType, DefaultModel                               string
	UseFullURL                                                                 bool
	ModelMapping                                                               map[string][]string
	IncludeHistoryThinking, DisablePromptCacheInjection, DisablePromptCacheKey bool
	RequireReasoningContent, ParseEmbeddedReasoning, EnablePreviousResponseID  bool
	StripThoughtSignature, InjectDummyThoughtSignature                         bool
	ReasoningOutputMode, ReasoningEffort, PersistentMode                       string
	ExtraParams                                                                map[string]string
	ParsedExtraParams                                                          []ParsedExtraParam
	Compatibility                                                              bool
	ClientIdentity                                                             string
	ResolveModel                                                               func(string) string
	Identity                                                                   func(string) upstreamcontrol.Identity
}

// ResolveExtraParams 返回按路径排序后的解析结果；若预解析快照与当前 ExtraParams 逐项匹配则零分配复用。
func (o *ConversionOptions) ResolveExtraParams() ([]ParsedExtraParam, error) {
	if o == nil || len(o.ExtraParams) == 0 {
		return nil, nil
	}
	if len(o.ParsedExtraParams) == len(o.ExtraParams) {
		matched := true
		for _, item := range o.ParsedExtraParams {
			if raw, ok := o.ExtraParams[item.Key]; !ok || raw != item.RawValue {
				matched = false
				break
			}
		}
		if matched {
			return o.ParsedExtraParams, nil
		}
	}
	parsed, err := ParseExtraParams(o.ExtraParams)
	if err != nil {
		return nil, err
	}
	keys := sortedParamKeys(o.ExtraParams)
	result := make([]ParsedExtraParam, 0, len(parsed))
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if val, ok := parsed[key]; ok {
			result = append(result, ParsedExtraParam{Key: key, RawValue: o.ExtraParams[rawKey], Value: val})
		}
	}
	return result, nil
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
