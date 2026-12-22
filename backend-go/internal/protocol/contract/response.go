package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

// ValidateResponse 校验转换前必需的响应结构，原生未知字段不受影响。
func ValidateResponse(protocol string, data []byte) error {
	if !gjson.ValidBytes(data) {
		return fmt.Errorf("%w：上游 %s 响应不是有效 JSON 对象", codec.ErrInvalidResponse, protocol)
	}
	return ValidateResponseResult(protocol, gjson.ParseBytes(data))
}

// ValidateResponseResult 只把结构或字段错误标为无效响应，跨协议表示限制不属于数据损坏。
func ValidateResponseResult(protocol string, root gjson.Result) error {
	return ResponseValidationError(codec.ErrInvalidResponse, validateResponseStructure(protocol, root))
}

// ResponseValidationError 给结构校验失败标注数据来源，不把已有的表示限制改判为数据损坏。
func ResponseValidationError(invalid, err error) error {
	if err == nil || errors.Is(err, codec.ErrResponseConversion) || types.IsUnsupportedProtocol(err) {
		return err
	}
	return fmt.Errorf("%w: %w", invalid, err)
}

// CandidateIndexError 区分索引格式错误和转换器只能处理首个候选的限制。调用方决定是否接受该索引。
func CandidateIndexError(index gjson.Result, label string) error {
	if index.Type != gjson.Number || index.Float() < 0 || index.Float() != float64(index.Int()) {
		return fmt.Errorf("%w：%s 索引必须是非负整数", codec.ErrInvalidEvent, label)
	}
	return fmt.Errorf("%w：%s 只支持 index 为 0 的候选", codec.ErrResponseConversion, label)
}

func validateResponseStructure(protocol string, root gjson.Result) error {
	if root.Type == gjson.Null {
		return fmt.Errorf("上游 %s 响应 不能为 null", protocol)
	}
	if !root.IsObject() {
		return fmt.Errorf("上游 %s 响应 不是有效 JSON 对象", protocol)
	}
	if failure := root.Get("error"); failure.Exists() && failure.Type != gjson.Null {
		var val any
		if json.Unmarshal([]byte(failure.Raw), &val) == nil {
			return fmt.Errorf("上游 %s 返回错误: %v", protocol, val)
		}
		return fmt.Errorf("上游 %s 返回错误: %s", protocol, failure.Raw)
	}
	switch protocol {
	case "openai":
		choices := root.Get("choices")
		if !choices.IsArray() {
			return fmt.Errorf("转换 Chat 响应需要恰好一个 choice")
		}
		var firstChoice gjson.Result
		choiceCount := 0
		choices.ForEach(func(_, item gjson.Result) bool {
			choiceCount++
			if choiceCount == 1 {
				firstChoice = item
				return true
			}
			return false
		})
		if choiceCount > 1 {
			return fmt.Errorf("%w：转换 Chat 响应需要恰好一个 choice", codec.ErrResponseConversion)
		}
		if choiceCount == 0 {
			return fmt.Errorf("转换 Chat 响应需要恰好一个 choice")
		}
		message := firstChoice.Get("message")
		if !message.IsObject() {
			return fmt.Errorf("Chat choice 缺少 message 对象")
		}
		if err := responseFinish(protocol, firstChoice.Get("finish_reason")); err != nil {
			return err
		}
		var toolErr error
		message.Get("tool_calls").ForEach(func(_, call gjson.Result) bool {
			if strings.TrimSpace(call.Get("id").String()) == "" || strings.TrimSpace(call.Get("function.name").String()) == "" {
				toolErr = fmt.Errorf("上游 Chat 工具缺少调用 ID 或名称")
				return false
			}
			if err := ValidateArguments(call.Get("function.arguments").String(), call.Get("id").String()); err != nil {
				toolErr = err
				return false
			}
			return true
		})
		if toolErr != nil {
			return toolErr
		}
	case "gemini":
		candidates := root.Get("candidates")
		if !candidates.IsArray() {
			return fmt.Errorf("转换 Gemini 响应需要恰好一个 candidate")
		}
		var candidate gjson.Result
		candCount := 0
		candidates.ForEach(func(_, item gjson.Result) bool {
			candCount++
			if candCount == 1 {
				candidate = item
				return true
			}
			return false
		})
		if candCount > 1 {
			return fmt.Errorf("%w：转换 Gemini 响应需要恰好一个 candidate", codec.ErrResponseConversion)
		}
		if candCount == 0 {
			return fmt.Errorf("转换 Gemini 响应需要恰好一个 candidate")
		}
		if !candidate.IsObject() {
			return fmt.Errorf("Gemini candidate 必须是对象")
		}
		if content := candidate.Get("content"); content.Exists() {
			if !content.IsObject() {
				return fmt.Errorf("Gemini candidate.content 必须是对象")
			}
			if parts := content.Get("parts"); parts.Exists() && !parts.IsArray() {
				return fmt.Errorf("Gemini candidate.content.parts 必须是数组")
			}
		}
		if err := responseFinish(protocol, candidate.Get("finishReason")); err != nil {
			return err
		}
	case "claude":
		if !root.Get("content").IsArray() {
			return fmt.Errorf("Claude 响应缺少 content 数组")
		}
		if err := responseFinish(protocol, root.Get("stop_reason")); err != nil {
			return err
		}
	}
	if protocol == "responses" {
		return nil
	}
	return ResponseContentResult(protocol, root)
}

// 普通响应必须自带完成证据；有结束原因但无法映射时保留 Finish 的转换错误。
func responseFinish(protocol string, reason gjson.Result) error {
	if reason.Type != gjson.String || reason.String() == "" {
		return fmt.Errorf("上游 %s 普通响应缺少有效结束原因", protocol)
	}
	_, err := Finish(protocol, reason.String())
	return err
}
