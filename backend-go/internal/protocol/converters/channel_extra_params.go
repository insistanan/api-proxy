package converters

import (
	"fmt"
	"log"
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
)

// ApplyChannelExtraParams 把渠道自定义参数写入最终上游请求体。
// 模型映射、协议转换与思考强度覆盖之后生效，强制推理模式仍可覆盖对应字段。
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
	params, err := upstream.ResolveExtraParams()
	if err != nil {
		return err
	}
	if len(params) == 0 {
		return nil
	}
	if upstream.ServiceType == "openai" || upstream.ServiceType == "chat" {
		maxTokens := false
		maxCompletion := false
		for _, item := range params {
			switch item.Key {
			case "max_tokens":
				maxTokens = true
			case "max_completion_tokens":
				maxCompletion = true
			}
		}
		if maxTokens && maxCompletion {
			return &conversion.OptionsError{Message: "Chat 渠道不能同时设置 max_tokens 和 max_completion_tokens"}
		}
		// 渠道明确选择预算字段时，移除转换器按模型生成的另一个互斥字段。
		if maxTokens {
			if err := editor.delete("max_completion_tokens"); err != nil {
				return err
			}
		} else if maxCompletion {
			if err := editor.delete("max_tokens"); err != nil {
				return err
			}
		}
	}
	followPersistent := upstream.ServiceType == "responses" && (upstream.PersistentMode == "" || upstream.PersistentMode == "inherit")
	hadPersistent := followPersistent && editor.get(persistentPath).IsObject()
	var keysSummary string
	if len(params) == 1 {
		item := params[0]
		if err := editor.set(item.Key, item.Value); err != nil {
			return fmt.Errorf("写入渠道自定义参数 %s 失败: %w", item.Key, err)
		}
		keysSummary = item.Key
	} else {
		var sb strings.Builder
		for i, item := range params {
			if err := editor.set(item.Key, item.Value); err != nil {
				return fmt.Errorf("写入渠道自定义参数 %s 失败: %w", item.Key, err)
			}
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(item.Key)
		}
		keysSummary = sb.String()
	}
	if followPersistent {
		if err := reconcileExtraReasoning(editor, params, hadPersistent); err != nil {
			return err
		}
	}
	log.Printf("[ExtraParams] 渠道 %s 已覆盖请求参数: %s", upstream.Name, keysSummary)
	return nil
}
