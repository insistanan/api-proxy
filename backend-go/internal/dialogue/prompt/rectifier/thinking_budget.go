package rectifier

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const minimumBudget = 1024

var minimumRejection = regexp.MustCompile(`\bbudget_tokens\b[: ]+(input should be |must be )?(greater than or equal to |>=\s*)1024\b`)

// 仅识别上游的错误消息，避免误匹配响应中回显的请求字段。
func rejectionMessage(response []byte) string {
	if !gjson.ValidBytes(response) {
		return ""
	}
	message := gjson.GetBytes(response, "error.message")
	if !message.Exists() {
		message = gjson.GetBytes(response, "message")
	}
	return strings.ToLower(strings.TrimSpace(message.Str))
}

// RectifyThinkingBudget 只修正上游明确拒绝的约束，绝不扩大输出上限。
func RectifyThinkingBudget(body, response []byte) ([]byte, bool, error) {
	message := rejectionMessage(response)
	if !strings.Contains(message, "budget_tokens") {
		return body, false, nil
	}
	belowMinimum := minimumRejection.MatchString(message)
	aboveMaximum := strings.Contains(message, "max_tokens must be greater than budget_tokens") ||
		strings.Contains(message, "budget_tokens exceeds max_tokens") || strings.Contains(message, "budget_tokens must be less than max_tokens")
	if !belowMinimum && !aboveMaximum {
		return body, false, nil
	}
	if !gjson.ValidBytes(body) {
		return body, false, fmt.Errorf("思考预算请求体不是合法 JSON")
	}
	root := gjson.ParseBytes(body)
	if root.Get("thinking.type").Str != "enabled" || !root.Get("thinking.budget_tokens").Exists() || !root.Get("max_tokens").Exists() {
		return body, false, nil
	}
	budget, err := strconv.ParseInt(root.Get("thinking.budget_tokens").Raw, 10, 64)
	if err != nil {
		return body, false, fmt.Errorf("解析 thinking.budget_tokens: %w", err)
	}
	limit, err := strconv.ParseInt(root.Get("max_tokens").Raw, 10, 64)
	if err != nil {
		return body, false, fmt.Errorf("解析 max_tokens: %w", err)
	}
	if limit <= minimumBudget {
		return body, false, nil
	}
	var adjusted int64
	switch {
	case belowMinimum && budget < minimumBudget:
		adjusted = minimumBudget
	case aboveMaximum && budget >= limit:
		adjusted = limit - 1
	default:
		return body, false, nil
	}
	updated, err := sjson.SetBytes(body, "thinking.budget_tokens", adjusted)
	if err != nil {
		return body, false, fmt.Errorf("写入思考预算: %w", err)
	}
	return updated, true, nil
}
