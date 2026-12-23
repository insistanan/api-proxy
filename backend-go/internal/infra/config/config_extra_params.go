package config

import (
	"maps"
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
)

// 渠道只有一套自定义参数语法。校验时保留解析结果，避免发布和每次请求重复解析 JSON。
func normalizeChannelParams(kind string, upstream *UpstreamConfig) (bool, error) {
	if len(upstream.ExtraParams) != 0 && !IsConversationChannelKind(kind) {
		return false, proxyConfigErrorf("通用自定义参数只能用于 Messages、Responses、Gemini 和 Chat 渠道")
	}
	if kind != "images" {
		if len(upstream.ImagesExtraParams) != 0 {
			return false, proxyConfigErrorf("图片自定义参数只能用于 Images 渠道")
		}
		if upstream.parsedExtraParams.Matches(upstream.ExtraParams) {
			return false, nil
		}
		params, parsed, err := conversion.PrepareExtraParams(upstream.ExtraParams)
		if err != nil {
			return false, err
		}
		changed := !maps.Equal(params, upstream.ExtraParams)
		upstream.ExtraParams, upstream.parsedExtraParams = params, parsed
		return changed, nil
	}
	format := strings.TrimSpace(upstream.ImagesOutputFormat)
	changed := format != upstream.ImagesOutputFormat
	upstream.ImagesOutputFormat = format
	if upstream.parsedImagesParams.Matches(upstream.ImagesExtraParams) {
		return changed, nil
	}
	params, parsed, err := conversion.PrepareImagesExtraParams(upstream.ImagesExtraParams)
	if err != nil {
		return false, err
	}
	changed = changed || !maps.Equal(params, upstream.ImagesExtraParams)
	upstream.ImagesExtraParams, upstream.parsedImagesParams = params, parsed
	return changed, nil
}
