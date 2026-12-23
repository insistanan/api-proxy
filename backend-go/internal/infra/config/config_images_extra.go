package config

import "insistanan/api-proxy/internal/infra/conversion"

// ImagesRequestParams 返回请求独占的顶层映射；输出格式覆盖不能改写渠道快照。
func (u *UpstreamConfig) ImagesRequestParams() (map[string]any, error) {
	if u == nil || len(u.ImagesExtraParams) == 0 {
		return nil, nil
	}
	params := u.parsedImagesParams
	if !params.Matches(u.ImagesExtraParams) {
		_, parsed, err := conversion.PrepareImagesExtraParams(u.ImagesExtraParams)
		if err != nil {
			return nil, &ConfigError{Message: err.Error(), Cause: err}
		}
		params = parsed
	}
	result := make(map[string]any, len(params))
	for _, item := range params {
		result[item.Key] = item.Value
	}
	return result, nil
}
