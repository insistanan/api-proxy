// Package decisions 提供 Decisions API 的原样透传代理。
package decisions

import (
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/streams"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/proxycore"
)

var nativeJSON = streams.NativeJSONSpec{
	Kind:             scheduler.ChannelKindDecisions,
	LogName:          "Decisions",
	Path:             "/decisions",
	ValidateUpstream: config.ValidateDecisionsUpstream,
	ExtractPrompts:   extractDecisionPrompts,
}

// Handler Decisions API 代理处理器。
// Decisions 是独立一等公民：只走 Decisions 渠道池，请求原样透传到 {baseUrl}/v1/decisions。
// 不接入内容安全管道（不做敏感数据检测与脱敏），仅负责鉴权、模型映射、调度与故障转移。
func Handler(env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler) gin.HandlerFunc {
	return nativeJSON.Handler(env, cfg, sch)
}

// extractDecisionPrompts 把 state 与 questions 中的文本抽取为会话观测用的 prompt。
// 只做文本收集，不改变透传给上游的请求体。
func extractDecisionPrompts(payload map[string]interface{}) []string {
	var prompts []string
	collectStrings(payload["state"], &prompts)
	questions, _ := payload["questions"].(map[string]interface{})
	keys := make([]string, 0, len(questions))
	for key := range questions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		question, _ := questions[key].(map[string]interface{})
		if question == nil {
			continue
		}
		collectStrings(question["instructions"], &prompts)
		collectStrings(question["criteria"], &prompts)
	}
	return proxycore.NormalizePromptTexts(strings.Join(prompts, "\n"))
}

func collectStrings(value interface{}, out *[]string) {
	switch typed := value.(type) {
	case string:
		if text := strings.TrimSpace(typed); text != "" {
			*out = append(*out, text)
		}
	case []interface{}:
		for _, item := range typed {
			collectStrings(item, out)
		}
	case map[string]interface{}:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			collectStrings(typed[key], out)
		}
	}
}
