package types

import (
	"bytes"
	"encoding/json"
)

// UnmarshalJSON 仅对原生 input 保留数字字面值，避免未知业务字段经历史保存后失真。
// 采样、预算等已知字段仍按各自声明的类型解码。
func (r *ResponsesRequest) UnmarshalJSON(data []byte) error {
	decoded, err := ParseResponsesRequestEnvelope(data)
	if err != nil {
		return err
	}
	if raw, ok := decoded.Input.(json.RawMessage); ok {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&decoded.Input); err != nil {
			return err
		}
	}
	*r = decoded
	return nil
}

// ParseResponsesRequestEnvelope 校验请求字段，但 input 借用不可变正文，不物化整段历史树。
// 返回值只在原始正文未被修改时有效；需要转换或持久化时再解析 Input。
func ParseResponsesRequestEnvelope(data []byte) (ResponsesRequest, error) {
	type wire ResponsesRequest
	var decoded wire
	var payload struct {
		*wire
		Input borrowedResponsesInput `json:"input"`
	}
	payload.wire = &decoded
	if err := json.Unmarshal(data, &payload); err != nil {
		return ResponsesRequest{}, err
	}
	if len(payload.Input.data) > 0 && !bytes.Equal(payload.Input.data, []byte("null")) {
		decoded.Input = json.RawMessage(payload.Input.data)
	}
	return ResponsesRequest(decoded), nil
}

type borrowedResponsesInput struct{ data []byte }

func (input *borrowedResponsesInput) UnmarshalJSON(data []byte) error {
	input.data = data
	return nil
}
