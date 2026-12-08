package converters

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
)

// ApplyChannelExtraParams 把渠道自定义参数写入最终上游请求体。
// 调用点必须在模型映射、协议转换、思考覆盖等所有改写之后，渠道值覆盖客户端同名字段。
// 参数名是上游协议自己的字段路径；无法写入时显式报错，不跳过。
func ApplyChannelExtraParams(body []byte, source conversion.ConversionSource) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if upstream == nil || len(upstream.ExtraParams) == 0 {
		return body, nil
	}
	editor, err := newChannelRequestEditor(body)
	if err != nil {
		return nil, err
	}
	if err := applyChannelExtraParams(editor, upstream); err != nil {
		return nil, err
	}
	return editor.bytes()
}

// ApplyChannelRequestOverrides 在同一次正文拼接中依次应用思考与自定义参数。
func ApplyChannelRequestOverrides(body []byte, source conversion.ConversionSource, model string) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if !HasChannelReasoningOverride(upstream) && (upstream == nil || len(upstream.ExtraParams) == 0) {
		return body, nil
	}
	editor, err := newChannelRequestEditor(body)
	if err != nil {
		return nil, err
	}
	if HasChannelReasoningOverride(upstream) {
		if err := applyChannelReasoning(editor, upstream, model); err != nil {
			return nil, err
		}
	}
	if len(upstream.ExtraParams) > 0 {
		if err := applyChannelExtraParams(editor, upstream); err != nil {
			return nil, err
		}
	}
	return editor.bytes()
}

func applyChannelExtraParams(editor *channelRequestEditor, upstream *conversion.ConversionOptions) error {
	params, err := conversion.ParseExtraParams(upstream.ExtraParams)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := editor.set(key, params[key]); err != nil {
			return fmt.Errorf("写入渠道自定义参数 %s 失败: %w", key, err)
		}
	}
	log.Printf("[ExtraParams] 渠道 %s 已覆盖请求参数: %s", upstream.Name, strings.Join(keys, ", "))
	return nil
}
