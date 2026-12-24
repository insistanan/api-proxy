package converters

import "strings"

// ChatOutputTokenLimitField 统一各入口转 Chat 时的预算字段，沿用 Messages
// 对 OpenAI 推理模型和 Kimi/Moonshot 的兼容判据。
func ChatOutputTokenLimitField(model string) string {
	value := strings.ToLower(model)
	if strings.Contains(value, "o1") || strings.Contains(value, "o3") ||
		strings.Contains(value, "o4") || strings.Contains(value, "gpt-5") ||
		IsKimiOrMoonshot(value) {
		return "max_completion_tokens"
	}
	return "max_tokens"
}

// IsKimiOrMoonshot 识别 Kimi/Moonshot 系列；模型名、渠道名与地址共用同一判据。
func IsKimiOrMoonshot(value string) bool {
	value = strings.ToLower(value)
	return strings.Contains(value, "kimi") || strings.Contains(value, "moonshot")
}
