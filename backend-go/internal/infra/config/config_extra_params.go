package config

import "insistanan/api-proxy/internal/infra/conversion"

// normalizeExtraParams 把转换层的参数校验错误统一成配置错误。
func normalizeExtraParams(params map[string]string) (map[string]string, error) {
	normalized, err := conversion.NormalizeExtraParams(params)
	if err != nil {
		return nil, &ConfigError{Message: err.Error()}
	}
	return normalized, nil
}

// validateChannelExtraParams 只允许四类对话渠道配置通用自定义参数；
// 其他渠道不走这条请求体改写，保留非空配置会让用户误以为已生效。
func validateChannelExtraParams(kind string, upstream *UpstreamConfig) error {
	switch kind {
	case "messages", "responses", "gemini", "chat":
		normalized, err := normalizeExtraParams(upstream.ExtraParams)
		if err != nil {
			return err
		}
		upstream.ExtraParams = normalized
		return nil
	default:
		if len(upstream.ExtraParams) > 0 {
			return &ConfigError{Message: "通用自定义参数只能用于 Messages、Responses、Gemini 和 Chat 渠道"}
		}
		return nil
	}
}
