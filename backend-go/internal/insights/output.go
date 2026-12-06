package insights

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ParseOutput 只接受完整 JSON 对象，不修补模型输出，不忽略未知字段。
func ParseOutput(text string, target any) error {
	original := text
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```json\n") || strings.HasPrefix(text, "```json\r\n") {
		if !strings.HasSuffix(text, "```") {
			return outputError(original, fmt.Errorf("JSON 代码块未结束"))
		}
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(text, "```json"), "```"))
	}
	if !strings.HasPrefix(text, "{") {
		return outputError(original, fmt.Errorf("输出必须是单个 JSON 对象"))
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return outputError(text, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return outputError(text, fmt.Errorf("JSON 对象存在多余内容"))
	}
	return nil
}
func outputError(text string, err error) error {
	return fmt.Errorf("模型输出解析失败: %w；输出预览：%s", err, firstRunes(text, 300))
}
