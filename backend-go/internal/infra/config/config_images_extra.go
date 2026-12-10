package config

import "insistanan/api-proxy/internal/infra/conversion"

func normalizeImagesExtraParams(params map[string]string) (map[string]string, error) {
	normalized, err := conversion.NormalizeImagesExtraParams(params)
	if err != nil {
		return nil, &ConfigError{Message: err.Error()}
	}
	return normalized, nil
}

func ParseImagesExtraParams(params map[string]string) (map[string]any, error) {
	parsed, err := conversion.ParseImagesExtraParams(params)
	if err != nil {
		return nil, &ConfigError{Message: err.Error()}
	}
	return parsed, nil
}
