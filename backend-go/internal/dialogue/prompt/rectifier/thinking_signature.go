package rectifier

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var signatureLocation = regexp.MustCompile(`^messages\.(\d{1,9})\.content\.(\d{1,9})(\.signature)?:\s*(.+)$`)

func IsSignatureRejection(response []byte) bool {
	message := rejectionMessage(response)
	return strings.Contains(message, "signature") && signatureLocation.MatchString(message)
}

// RectifyThinkingSignature 只移除明确被拒绝的旧思考块或正文上的多余字段。
// 工具调用链可能跨多条消息，只有后续出现独立用户输入才能确定旧轮次已经结束。
func RectifyThinkingSignature(body, response, sent []byte) ([]byte, bool, error) {
	match := signatureLocation.FindStringSubmatch(rejectionMessage(response))
	if match == nil {
		return body, false, nil
	}
	reason := strings.TrimSuffix(match[4], ".")
	extra := match[3] != "" && reason == "extra inputs are not permitted"
	invalid := reason == "invalid 'signature' in 'thinking' block" || reason == "invalid signature in thinking block" ||
		(match[3] != "" && (reason == "field required" || reason == "invalid signature"))
	if !extra && !invalid {
		return body, false, nil
	}
	if !gjson.ValidBytes(body) {
		return body, false, fmt.Errorf("思考签名请求体不是合法 JSON")
	}
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return body, false, nil
	}
	// 出站前可能合并相邻工具结果，序号相同也要确认消息没有错位。
	message := messages.Get(match[1])
	wireMessages := gjson.GetBytes(sent, "messages")
	if !wireMessages.IsArray() || messages.Get("#").Int() != wireMessages.Get("#").Int() || message.Raw != wireMessages.Get(match[1]).Raw {
		return body, false, nil
	}
	content := message.Get("content")
	if message.Get("role").Str != "assistant" || !content.IsArray() || !hasLaterUserTurn(messages, match[1]) {
		return body, false, nil
	}
	for _, item := range content.Array() {
		switch item.Get("type").Str {
		case "text", "thinking", "redacted_thinking":
		default:
			return body, false, nil
		}
	}
	block := content.Get(match[2])
	path := "messages." + match[1] + ".content." + match[2]
	if extra && block.Get("type").Str == "text" && block.Get("signature").Exists() {
		path += ".signature"
	} else if !invalid || block.Get("type").Str != "thinking" || !content.Get(`#(type=="text")`).Exists() {
		return body, false, nil
	}
	updated, err := sjson.DeleteBytes(body, path)
	if err != nil {
		return body, false, fmt.Errorf("移除上游拒绝的 %s: %w", path, err)
	}
	return updated, true, nil
}

func hasLaterUserTurn(messages gjson.Result, index string) bool {
	found, later := false, false
	messages.ForEach(func(key, message gjson.Result) bool {
		if key.String() == index {
			found = true
		} else if found && message.Get("role").Str == "user" {
			content := message.Get("content")
			later = strings.TrimSpace(content.Str) != "" || (content.IsArray() && content.Get(`#(type=="text")`).Exists() && !content.Get(`#(type=="tool_result")`).Exists())
		}
		return !later
	})
	return later
}
