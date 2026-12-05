package proxycore

// 入站请求无法解析时按 Anthropic 错误信封返回，客户端（Claude Code 等）只认这种结构。
func ClaudeErrorBody(errType, message string) map[string]any {
	return map[string]any{
		"type":  "error",
		"error": map[string]any{"type": errType, "message": message},
	}
}
