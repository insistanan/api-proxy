// 同候选协议兼容重试：能力探测、等价转义、思考整流与图片降级。
package proxycore

import (
	"fmt"
	"log"
	"net/http"

	"insistanan/api-proxy/internal/dialogue/prompt/rectifier"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/safety/mediasanitizer"
)

// retryCompatibility 只对明确拒绝的响应尝试下一种兼容策略，每种最多一次。
func (r *allKeysRunner) retryCompatibility(step candidateAttempt, resp *http.Response, rejection upstreamRejection) (*http.Response, upstreamRejection, candidateOutcome) {
	up := step.upstream
	apiType := r.APIType
	var outcome candidateOutcome
	// 成功或已决定候选去留时结束。只有收到新的完整拒绝响应才继续判定。
	retry := func(requestBody []byte, restoreAfter bool, thinkingRepair string) bool {
		RestoreRequestBody(r.Context, requestBody)
		if restoreAfter {
			defer RestoreRequestBody(r.Context, r.RequestBody)
		}
		resp, outcome = r.prepareAndSend(&step, thinkingRepair)
		if outcome.action != candidateContinue || resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return true
		}
		var err error
		rejection, err = readUpstreamErrorBody(resp)
		if cancelErr := r.Context.Request.Context().Err(); cancelErr != nil {
			outcome = step.cancelResponse(resp.StatusCode, cancelErr)
			return true
		}
		if err != nil {
			// 不能用首次拒绝的状态或不完整的重试正文继续判定。
			err = fmt.Errorf("读取重试响应体失败: %w", err)
			step.finish(attemptResult{status: attemptFailed, statusCode: upstreamNetworkFailure(err).Status, errorType: httpclient.BodyErrorType(err, "read_body"), errorMessage: err.Error(), retried: true})
			outcome = step.failAddress(err)
			return true
		}
		outcome = r.handleRejection(step, resp, rejection)
		return outcome.action != candidateContinue
	}

	if !up.DisablePromptCacheKey && IsPromptCacheKeyUnsupported(resp.StatusCode, rejection.body) {
		log.Printf("[%s-ChannelCapability] 渠道 %s 不支持 prompt_cache_key，移除后使用同一 key 重试一次", apiType, up.Name)
		r.capabilities.disablePromptCacheKey = true
		up.DisablePromptCacheKey = true
		if err := r.ConfigManager.MarkPromptCacheKeyUnsupported(string(r.Kind), up.ID); err != nil {
			log.Printf("[%s-ChannelCapability] 持久化 prompt_cache_key 能力失败: %v", apiType, err)
		}
		if retry(r.RequestBody, false, "") {
			return resp, upstreamRejection{}, outcome
		}
	}

	// 只有历史原文可恢复时才重试，历史缺失由准备阶段返回请求错误。
	if (r.Kind == scheduler.ChannelKindMessages || r.Kind == scheduler.ChannelKindResponses) && up.ServiceType == "openai" && !up.RequireReasoningContent && IsReasoningContentRequired(resp.StatusCode, rejection.body) {
		log.Printf("[%s-ChannelCapability] 渠道 %s 要求完整 reasoning_content，校验原文后准备同 key 重试", apiType, up.Name)
		r.capabilities.requireReasoningContent = true
		up.RequireReasoningContent = true
		if err := r.ConfigManager.MarkReasoningContentRequired(string(r.Kind), up.ID); err != nil {
			log.Printf("[%s-ChannelCapability] 持久化 reasoning_content 能力失败: %v", apiType, err)
		}
		if retry(r.RequestBody, false, "") {
			return resp, upstreamRejection{}, outcome
		}
	}

	// 某些 Responses 中转直接检查原始 JSON 字节，转义时保持解码值不变。
	if r.Kind == scheduler.ChannelKindResponses && up.ServiceType == "responses" && upstreamreq.IsContentPolicyErrorBody(rejection.body) {
		escaped, changed, err := buildContentPolicyCompatibilityBody(r.RequestBody)
		if err != nil {
			log.Printf("[%s-ContentPolicy] 构建等价 JSON 转义请求失败: %v", apiType, err)
		} else if changed {
			log.Printf("[%s-ContentPolicy] 使用等价 JSON Unicode 转义在同一渠道重试一次", apiType)
			if retry(escaped, true, "") {
				return resp, upstreamRejection{}, outcome
			}
		}
	}

	// 只有 Messages 直连的参数拒绝可直接映射回原请求，且每次只修一类错误。
	if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) &&
		r.Kind == scheduler.ChannelKindMessages && up.ServiceType == "claude" && !compactionRequest(r.Context).Native() && !converters.HasChannelReasoningOverride(up) {
		updated, operation, err := rectifyThinking(r.RequestBody, rejection.body, up.ExtraParams, resp.Request)
		if err != nil {
			log.Printf("[%s-Rectifier] 跳过思考整流，保留上游响应: %v", apiType, err)
		} else if operation != "" {
			log.Printf("[%s-Rectifier] %s后在同一渠道重试一次", apiType, operation)
			if retry(updated, true, operation) {
				return resp, upstreamRejection{}, outcome
			}
		}
	}

	if mediasanitizer.IsUnsupportedImageError(resp.StatusCode, rejection.body) {
		sanitized, modified, count := mediasanitizer.SanitizeImagesWithMarker(r.RequestBody)
		if modified {
			log.Printf("[%s-MediaSanitizer] 捕获模型模态拒绝错误，已将 %d 处图片降级为纯文本占位符并在同一渠道重试", apiType, count)
			if retry(sanitized, true, "") {
				return resp, upstreamRejection{}, outcome
			}
		}
	}
	return resp, rejection, outcome
}

// 渠道覆盖的预算会在重建时再次生效，不能仅修改入口值后重复发送。
func rectifyThinking(body, rejection []byte, params map[string]string, sent *http.Request) ([]byte, string, error) {
	if rectifier.IsSignatureRejection(rejection) {
		if sent == nil || sent.GetBody == nil {
			return body, "", nil
		}
		replay, err := sent.GetBody()
		if err != nil {
			return body, "", err
		}
		defer replay.Close()
		wire, err := upstreamreq.ReadBufferedBody(&http.Request{Body: replay})
		if err != nil {
			return body, "", err
		}
		updated, applied, err := rectifier.RectifyThinkingSignature(body, rejection, wire)
		if applied {
			return updated, "思考签名整流", nil
		}
		return body, "", err
	}
	for _, field := range []string{"thinking", "thinking.type", "thinking.budget_tokens", "max_tokens"} {
		if _, overridden := params[field]; overridden {
			return body, "", nil
		}
	}
	updated, applied, err := rectifier.RectifyThinkingBudget(body, rejection)
	if applied {
		return updated, "思考预算整流", nil
	}
	return body, "", err
}
