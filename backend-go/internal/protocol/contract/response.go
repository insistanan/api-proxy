package contract

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// ValidateResponse 校验转换前必需的响应结构，原生未知字段不受影响。
func ValidateResponse(protocol string, data []byte) error {
	if !gjson.ValidBytes(data) {
		return fmt.Errorf("上游 %s 响应 不是有效 JSON 对象", protocol)
	}
	return ValidateResponseResult(protocol, gjson.ParseBytes(data))
}

// ValidateResponseResult 对已通过语法校验的 gjson 根节点执行响应结构校验，避免调用方重复解析。
func ValidateResponseResult(protocol string, root gjson.Result) error {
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
		if choiceCount != 1 {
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
		if candCount != 1 {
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

// 普通响应必须自带完成证据；流式增量可以暂缺终态，不能套用此校验。
func responseFinish(protocol string, reason gjson.Result) error {
	if reason.Type != gjson.String || reason.String() == "" {
		return fmt.Errorf("上游 %s 普通响应缺少有效结束原因", protocol)
	}
	_, err := Finish(protocol, reason.String())
	return err
}
