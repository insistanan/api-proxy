package types

import (
	"encoding/json"
	"fmt"

	"insistanan/api-proxy/internal/protocol/schema"
)

// 显式 null 或空字符串也占用字段名，避免原生转发和跨协议转换选择不同的值。
type geminiAliasField[T any] struct {
	present bool
	value   T
}

func (f *geminiAliasField[T]) UnmarshalJSON(data []byte) error {
	if f.present {
		return fmt.Errorf("Gemini 系统指令或缓存引用字段重复")
	}
	f.present = true
	return json.Unmarshal(data, &f.value)
}

func (r *GeminiRequest) UnmarshalJSON(data []byte) error {
	type request GeminiRequest
	var decoded *struct {
		request
		CamelSystem geminiAliasField[*GeminiContent] `json:"systemInstruction"`
		SnakeSystem geminiAliasField[*GeminiContent] `json:"system_instruction"`
		CamelCache  geminiAliasField[string]         `json:"cachedContent"`
		SnakeCache  geminiAliasField[string]         `json:"cached_content"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if decoded == nil {
		return fmt.Errorf("Gemini 请求必须是 JSON 对象")
	}
	if decoded.CamelSystem.present && decoded.SnakeSystem.present {
		return fmt.Errorf("不能同时指定 systemInstruction 和 system_instruction")
	}
	if decoded.CamelCache.present && decoded.SnakeCache.present {
		return fmt.Errorf("不能同时指定 cachedContent 和 cached_content")
	}
	// 跨协议转换读取结构化字段，原生转发仍保留调用方的字段名与原始正文。
	decoded.SystemInstruction = decoded.CamelSystem.value
	if decoded.SnakeSystem.present {
		decoded.SystemInstruction = decoded.SnakeSystem.value
	}
	decoded.CachedContent = decoded.CamelCache.value
	if decoded.SnakeCache.present {
		decoded.CachedContent = decoded.SnakeCache.value
	}
	*r = GeminiRequest(decoded.request)
	r.RawJSON = append(json.RawMessage(nil), data...)
	return nil
}

// JSONSchema 保留声明使用的方言；解码本身不删字段或放宽约束。
func (d GeminiFunctionDeclaration) JSONSchema() interface{} {
	if d.ParametersJSONSchema != nil {
		return d.ParametersJSONSchema
	}
	return schema.FromGemini(d.Parameters)
}
