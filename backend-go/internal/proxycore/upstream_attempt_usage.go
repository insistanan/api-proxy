package proxycore

import (
	"encoding/json"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"log"
	"net/http"
	"time"
)

func recordAttemptUsage(c *ProxyContext, observation *availabilityObservation, attemptID string, at time.Time, usage *types.Usage, tokens tokenusage.AttemptTokens) {
	if c == nil || c.Request == nil || observation == nil || (!observation.sent && observation.upstreamStatusCode == 0) {
		return
	}
	record := tokenusage.RecorderFrom(c.Request.Context())
	if record == nil {
		return
	}
	if usage == nil && observation.body != "" {
		usage = tokenusage.ExtractJSONUsage([]byte(observation.body))
		tokens = attemptTokens(attemptID, usage)
	}
	fact := tokenusage.Fact{AttemptID: attemptID, At: at, Protocol: observation.kind, Model: observation.model,
		Source: tokenusage.SourceUpstream}
	output := int64(tokenusage.OutputTokens(usage))
	switch {
	case usage == nil && rateLimitRejected(observation):
		// 明确的限流拒绝不属于执行后缺失用量的尝试。
		return
	case tokens.Input < 0 || output < 0 || tokens.CacheCreation < 0 || tokens.CacheRead < 0,
		tokens.Input == 0 && output == 0 && tokens.CacheCreation == 0 && tokens.CacheRead == 0:
		fact.Source = tokenusage.SourceMissing
	default:
		fact.Input, fact.Output, fact.InputTotal = tokens.Input, output, tokens.InputTotal
		fact.CacheCreation, fact.CacheRead = tokens.CacheCreation, tokens.CacheRead
		if usage.Estimated {
			fact.Source = tokenusage.SourceEstimated
		}
	}
	record(fact)
}

// attemptTokens 换算一次尝试的落盘口径；数据异常带尝试 ID 记录。
func attemptTokens(attemptID string, usage *types.Usage) tokenusage.AttemptTokens {
	tokens, err := tokenusage.AttemptNumbers(usage)
	if err != nil {
		log.Printf("[Proxy-Usage] attemptId=%s 用量数据异常: %v", attemptID, err)
	}
	return tokens
}

func rateLimitRejected(observation *availabilityObservation) bool {
	if observation.upstreamStatusCode != http.StatusTooManyRequests {
		return false
	}
	var body struct {
		Error json.RawMessage `json:"error"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(observation.body), &body); err != nil {
		return false
	}
	// 只识别标准拒绝信封；携带用量、截断或无法识别的响应仍标记缺失。
	return len(body.Error) > 0 && string(body.Error) != "null" && (len(body.Usage) == 0 || string(body.Usage) == "null")
}
