package cacheinject

import "insistanan/api-proxy/internal/protocol/prompt"

const MaxCacheBreakpoints = prompt.MaxCacheBreakpoints

type InjectionStats = prompt.InjectionStats

func CountExistingBreakpoints(payload map[string]interface{}) int {
	return prompt.CountExistingBreakpoints(payload)
}
func InjectPromptCacheBreakpoints(body []byte) ([]byte, bool, InjectionStats) {
	return prompt.InjectPromptCacheBreakpoints(body)
}
