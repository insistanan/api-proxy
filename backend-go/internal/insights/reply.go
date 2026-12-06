package insights

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// ResponseText 读取普通响应或流式合成后的 JSON；不把推理和工具参数混入助手回复。
func ResponseText(body []byte) (string, error) {
	if !gjson.ValidBytes(body) {
		return "", fmt.Errorf("助手响应正文不是有效 JSON")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return "", fmt.Errorf("助手响应正文必须是 JSON 对象")
	}
	if nested := root.Get("response"); nested.IsObject() {
		root = nested
	}
	texts := []string{}
	addContent := func(content gjson.Result) {
		if content.Type == gjson.String {
			texts = append(texts, content.String())
			return
		}
		for _, block := range content.Array() {
			kind := block.Get("type").String()
			if (kind == "text" || kind == "output_text" || kind == "") && !block.Get("thought").Bool() && block.Get("text").Type == gjson.String {
				texts = append(texts, block.Get("text").String())
			}
		}
	}
	switch {
	case root.Get("choices").IsArray():
		addContent(root.Get("choices.0.message.content"))
	case root.Get("output").IsArray():
		for _, item := range root.Get("output").Array() {
			if item.Get("type").String() == "message" || item.Get("role").String() == "assistant" {
				addContent(item.Get("content"))
			}
		}
	case root.Get("candidates").IsArray():
		addContent(root.Get("candidates.0.content.parts"))
	case root.Get("content").Exists():
		addContent(root.Get("content"))
	default:
		return "", fmt.Errorf("无法识别助手响应结构")
	}
	return limitReply(strings.Join(texts, "\n")), nil
}
