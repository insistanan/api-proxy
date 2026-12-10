package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// callJSON 保留模型调用的结果元数据，只有成功响应才执行严格解析。
func (s *Service) callJSON(ctx context.Context, request TextRequest, input, target any) (TextResult, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return TextResult{}, err
	}
	request.Input = s.redact(string(data))
	result, err := s.text(ctx, request)
	if err == nil {
		err = ParseOutput(s.redact(result.Text), target)
	}
	return result, err
}

func batchByBudget[T any](items []T, budget int, itemCost func(T) (int, error)) ([][]T, error) {
	batches := [][]T{}
	start, tokens := 0, 0
	for i, item := range items {
		cost, err := itemCost(item)
		if err != nil {
			return nil, err
		}
		if tokens > 0 && tokens+cost > budget {
			batches = append(batches, items[start:i])
			start, tokens = i, 0
		}
		tokens += cost
	}
	if start < len(items) {
		batches = append(batches, items[start:])
	}
	return batches, nil
}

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
