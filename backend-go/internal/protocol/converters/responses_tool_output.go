package converters

import (
	"strings"

	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

func isImageBlockType(typ string) bool {
	return typ == "image" || typ == "input_image" || typ == "image_url"
}

// responsesToolOutputBlocks 返回 function_call_output 的内容数组；字符串、空值或不含图片时返回 false，沿用原有文本路径。
func responsesToolOutputBlocks(content interface{}) ([]map[string]interface{}, bool) {
	if content == nil {
		return nil, false
	}
	if _, isString := content.(string); isString {
		return nil, false
	}
	blocks := visionmedia.NormalizeContentBlocks(content)
	for _, block := range blocks {
		if typ, _ := block["type"].(string); isImageBlockType(typ) {
			return blocks, true
		}
	}
	return nil, false
}

// responsesToolOutputToClaude 把含图片的工具输出转成 Claude tool_result 内容块。
func responsesToolOutputToClaude(content interface{}) (interface{}, error) {
	blocks, ok := responsesToolOutputBlocks(content)
	if !ok {
		return content, nil
	}
	out := make([]map[string]interface{}, 0, len(blocks))
	for _, block := range blocks {
		typ, _ := block["type"].(string)
		if isImageBlockType(typ) {
			image, ok := visionmedia.ToClaudeImageContentBlock(block)
			if !ok {
				return nil, contract.Invalid("工具输出中的图片缺少有效图片数据或 URL")
			}
			out = append(out, image)
			continue
		}
		text, ok := visionmedia.ExtractTextFromBlock(block)
		if !ok {
			return nil, contract.Unsupported("Responses → Claude 尚不支持工具输出内容块 %q", typ)
		}
		out = append(out, map[string]interface{}{"type": "text", "text": text})
	}
	return out, nil
}

// responsesToolOutputToGemini 构造 functionResponse：文本进 response.result，内联图片进 parts。
func responsesToolOutputToGemini(content interface{}) (map[string]interface{}, []types.GeminiPart, error) {
	blocks, ok := responsesToolOutputBlocks(content)
	if !ok {
		return map[string]interface{}{"result": content}, nil, nil
	}
	var texts []string
	var parts []types.GeminiPart
	for _, block := range blocks {
		typ, _ := block["type"].(string)
		if isImageBlockType(typ) {
			part, ok := visionmedia.ToGeminiImagePart(block, false)
			if !ok {
				return nil, nil, contract.Unsupported("Responses → Gemini 工具输出图片只支持 data URL 或 base64")
			}
			parts = append(parts, part)
			continue
		}
		text, ok := visionmedia.ExtractTextFromBlock(block)
		if !ok {
			return nil, nil, contract.Unsupported("Responses → Gemini 尚不支持工具输出内容块 %q", typ)
		}
		texts = append(texts, text)
	}
	return map[string]interface{}{"result": strings.Join(texts, "\n")}, parts, nil
}
