package converters

import (
	"strings"

	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

const defaultStructuredOutputName = "response"

// structuredOutput 是各协议结构化输出配置的公共语义：要求模型输出 JSON，可选带 JSON Schema。
// Schema 为空表示只要求合法 JSON 对象（Chat json_object、Gemini 仅 responseMimeType）。
type structuredOutput struct {
	Schema interface{}
	Name   string
	Strict *bool
}

func (s *structuredOutput) name() string {
	if strings.TrimSpace(s.Name) == "" {
		return defaultStructuredOutputName
	}
	return s.Name
}

// requireSchema 用于只能表达 JSON Schema 的目标（Claude output_config.format）。
func (s *structuredOutput) requireSchema(source, target string) error {
	if s.Schema == nil {
		return contract.Unsupported("%s → %s 无法表达不带 schema 的 JSON 输出", source, target)
	}
	return nil
}

func (s *structuredOutput) toClaudeOutputFormat() map[string]interface{} {
	return map[string]interface{}{"type": "json_schema", "schema": s.Schema}
}

func (s *structuredOutput) toChatResponseFormat() map[string]interface{} {
	if s.Schema == nil {
		return map[string]interface{}{"type": "json_object"}
	}
	schema := map[string]interface{}{"name": s.name(), "schema": s.Schema}
	if s.Strict != nil {
		schema["strict"] = *s.Strict
	}
	return map[string]interface{}{"type": "json_schema", "json_schema": schema}
}

func (s *structuredOutput) toResponsesTextFormat() map[string]interface{} {
	if s.Schema == nil {
		return map[string]interface{}{"format": map[string]interface{}{"type": "json_object"}}
	}
	format := map[string]interface{}{"type": "json_schema", "name": s.name(), "schema": s.Schema}
	if s.Strict != nil {
		format["strict"] = *s.Strict
	}
	return map[string]interface{}{"format": format}
}

func (s *structuredOutput) applyToGemini(cfg *types.GeminiGenerationConfig) {
	cfg.ResponseMimeType = "application/json"
	if s.Schema != nil {
		cfg.ResponseJSONSchema = s.Schema
	}
}

// parseResponsesTextFormat 读取 Responses 的 text.format；没有结构化要求时返回 nil。
func parseResponsesTextFormat(text interface{}) (*structuredOutput, error) {
	if text == nil {
		return nil, nil
	}
	textMap, ok := text.(map[string]interface{})
	if !ok {
		return nil, contract.Invalid("text 必须是对象")
	}
	raw, exists := textMap["format"]
	if !exists || raw == nil {
		return nil, nil
	}
	format, ok := raw.(map[string]interface{})
	if !ok {
		return nil, contract.Invalid("text.format 必须是对象")
	}
	switch kind, _ := format["type"].(string); kind {
	case "text":
		return nil, nil
	case "json_object":
		return &structuredOutput{}, nil
	case "json_schema":
		schema, ok := format["schema"].(map[string]interface{})
		if !ok {
			return nil, contract.Invalid("text.format.schema 必须是 JSON Schema 对象")
		}
		out := &structuredOutput{Schema: schema}
		out.Name, _ = format["name"].(string)
		if strict, ok := format["strict"].(bool); ok {
			out.Strict = &strict
		}
		return out, nil
	default:
		return nil, contract.Unsupported("不支持的 text.format 类型 %q", kind)
	}
}

// parseGeminiStructuredOutput 读取 Gemini generationConfig 的结构化输出。
// responseSchema 是 OpenAPI 子集方言（类型名、nullable 等与 JSON Schema 不同），不能无损映射；只接受 responseJsonSchema。
func parseGeminiStructuredOutput(cfg *types.GeminiGenerationConfig) (*structuredOutput, error) {
	if cfg == nil {
		return nil, nil
	}
	if cfg.ResponseSchema != nil {
		return nil, contract.Unsupported("Gemini responseSchema 是 OpenAPI 子集，无法等价映射；请改用 responseJsonSchema")
	}
	switch cfg.ResponseMimeType {
	case "", "text/plain":
		if cfg.ResponseJSONSchema != nil {
			return nil, contract.Invalid("responseJsonSchema 需要同时设置 responseMimeType=application/json")
		}
		return nil, nil
	case "application/json":
		if cfg.ResponseJSONSchema == nil {
			return &structuredOutput{}, nil
		}
		schema, ok := cfg.ResponseJSONSchema.(map[string]interface{})
		if !ok {
			return nil, contract.Invalid("responseJsonSchema 必须是 JSON Schema 对象")
		}
		return &structuredOutput{Schema: schema}, nil
	default:
		return nil, contract.Unsupported("不支持的 responseMimeType %q", cfg.ResponseMimeType)
	}
}
