package converters

import (
	"fmt"
	"maps"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/types"
)

func HasChannelReasoningOverride(source conversion.ConversionSource) bool {
	upstream := conversion.ConversionOptionsOf(source)
	return upstream != nil && upstream.ReasoningEffort != "" && upstream.ReasoningEffort != "inherit"
}

// RemoveRequestReasoningParameters 只清除请求级思考配置，不触碰历史内容、签名或会话链。
// 在协议转换之前执行，让被渠道覆盖的非法/冲突等级不再参与转换校验。
func RemoveRequestReasoningParameters(body []byte) ([]byte, error) {
	editor, err := newChannelRequestEditor(body)
	if err != nil {
		return nil, err
	}
	if err := removeRequestReasoningParameters(editor); err != nil {
		return nil, err
	}
	return editor.bytes()
}

func isEmptyJSONObject(value gjson.Result) bool {
	if !value.IsObject() {
		return true
	}
	empty := true
	value.ForEach(func(_, _ gjson.Result) bool {
		empty = false
		return false
	})
	return empty
}

var (
	reasoningRemovePaths      = [...]string{"thinking", "reasoning_effort", "reasoning.effort", "output_config.effort", "generationConfig.thinkingConfig"}
	reasoningContainerParents = [...]string{"reasoning", "output_config"}
	reasoningContainerOwners  = [...]struct {
		field string
		owner string
	}{
		{field: "reasoning", owner: "responses"},
		{field: "output_config", owner: "claude"},
		{field: "generationConfig", owner: "gemini"},
	}
)

func removeRequestReasoningParameters(editor *channelRequestEditor) error {
	for _, path := range reasoningRemovePaths {
		if err := editor.delete(path); err != nil {
			return err
		}
	}
	for _, path := range reasoningContainerParents {
		value := editor.get(path)
		if value.Exists() && isEmptyJSONObject(value) {
			if err := editor.delete(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// RemovePayloadReasoningParameters 在已解码的顶层 JSON map 上原地移除请求级思考配置，
// 与 RemoveRequestReasoningParameters 保持同一字段集合，避免热路径额外解析和序列化一次正文。
func RemovePayloadReasoningParameters(payload map[string]interface{}) {
	if payload == nil {
		return
	}
	for _, path := range reasoningRemovePaths {
		idx := strings.IndexByte(path, '.')
		if idx < 0 {
			delete(payload, path)
			continue
		}
		parentKey, childKey := path[:idx], path[idx+1:]
		if parent, ok := payload[parentKey].(map[string]interface{}); ok {
			if _, exists := parent[childKey]; exists {
				// 顶层可能是候选浅副本，不能改写其他候选共享的嵌套参数。
				parent = maps.Clone(parent)
				delete(parent, childKey)
				payload[parentKey] = parent
			}
		}
	}
	for _, parentKey := range reasoningContainerParents {
		raw, exists := payload[parentKey]
		if !exists {
			continue
		}
		if parent, ok := raw.(map[string]interface{}); !ok || len(parent) == 0 {
			delete(payload, parentKey)
		}
	}
}

// ApplyChannelReasoningOverride 在模型映射与协议转换完成后渲染实际协议的参数。
// 不支持的模型参数由上游明确拒绝，不删除参数重试或偷偷降档。
func ApplyChannelReasoningOverride(body []byte, source conversion.ConversionSource, model string) ([]byte, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if !HasChannelReasoningOverride(upstream) {
		return body, nil
	}
	editor, err := newChannelRequestEditor(body)
	if err != nil {
		return nil, err
	}
	if err := applyChannelReasoning(editor, upstream, model); err != nil {
		return nil, err
	}
	return editor.bytes()
}

func applyChannelReasoning(editor *channelRequestEditor, upstream *conversion.ConversionOptions, model string) error {
	if err := conversion.ValidateConversionReasoning(upstream); err != nil {
		return err
	}
	if err := removeRequestReasoningParameters(editor); err != nil {
		return err
	}
	if resolved := editor.get("model").String(); resolved != "" {
		model = resolved
	}
	// 只保留目标协议的配置容器，避免兼容扩展通过原生透传混入另一种协议。
	for _, entry := range reasoningContainerOwners {
		if upstream.ServiceType != entry.owner {
			if err := editor.delete(entry.field); err != nil {
				return err
			}
		}
	}
	// 渠道显式指定普通强度时，一并清除客户端持续思考所需的托管工具。
	if upstream.ServiceType == "responses" && editor.get(persistentPath).Exists() {
		if err := setPersistentMode(editor, false); err != nil {
			return err
		}
	}
	effort := upstream.ReasoningEffort
	if effort == "auto" {
		// 渠道自动与跟随请求不同：不发送请求级思考控制，使用模型默认。
		// Responses 的 summary 等选项也属于 reasoning 控制；历史 item 不受影响。
		return editor.delete("reasoning")
	}
	var path string
	var value interface{}
	switch upstream.ServiceType {
	case "openai":
		path, value = "reasoning_effort", effort
	case "responses":
		path, value = "reasoning.effort", effort
	case "claude":
		path = "thinking"
		if effort == "none" {
			value = map[string]interface{}{"type": "disabled"}
		} else {
			if err := validateClaudeThinkingToolChoice(editor.get("tool_choice").Value()); err != nil {
				return err
			}
			value = map[string]interface{}{"type": "adaptive"}
			if err := editor.set("output_config.effort", effort); err != nil {
				return err
			}
		}
	case "gemini":
		path = "generationConfig.thinkingConfig"
		var err error
		value, err = channelGeminiThinking(model, effort)
		if err != nil {
			return err
		}
	default:
		return &types.UnsupportedProtocolError{Err: fmt.Errorf("上游协议 %q 不支持渠道思考控制", upstream.ServiceType)}
	}
	return editor.set(path, value)
}

func channelGeminiThinking(model, effort string) (interface{}, error) {
	model = strings.ToLower(model)
	if strings.Contains(model, "gemini-2.5") {
		return responsesReasoningToGemini25Thinking(model, effort)
	}
	if effort == "none" {
		return nil, &types.UnsupportedProtocolError{Err: fmt.Errorf("模型 %q 无法通过 thinkingLevel 保证关闭思考；请选择支持关闭的模型", model)}
	}
	// level 模型直接发送选择的等级；不把 xhigh/max 静默折叠为 high。
	return &types.GeminiThinkingConfig{ThinkingLevel: effort, IncludeThoughts: true}, nil
}
