// 本文件收拢"上游失败/响应处理失败该怎么办"的错误类型与分类决策：
// decideUpstreamFailure 把状态码与响应体交给同包 failover_classify.go / content_policy_retry.go 的谓词
// （ShouldRetryWithNextKey / shouldFailoverToNextChannel，底层为 upstreamreq.ClassifyUpstreamStatus），
// classifyResponseProcessingError 把写回阶段的 error 归类；本文件只做"谓词结果 -> 本层动作"的映射。
package proxycore

import (
	"errors"

	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

type upstreamFailureAction uint8

const (
	upstreamFailureRespond upstreamFailureAction = iota
	upstreamFailureTryNextKey
	upstreamFailureTryNextChannel
)

type upstreamFailureDecision struct {
	action       upstreamFailureAction
	quotaRelated bool
	errorType    string
}

type responseProcessingAction uint8

const (
	responseProcessingClientCancelled responseProcessingAction = iota
	responseProcessingContentSafety
	responseProcessingContentSafetyHook
	responseProcessingLocalFailure
	responseProcessingRetryCandidate
	responseProcessingChannelFailure
)

type responseProcessingDecision struct {
	action    responseProcessingAction
	safetyErr *pipeline.ContentSafetyError
	hookErr   *pipeline.ContentSafetyHookError
}

func (a UpstreamAttempt) decideUpstreamFailure(statusCode int, rejection upstreamRejection) upstreamFailureDecision {
	body := rejection.body
	if a.isFreeAttempt() && rejection.failure.Kind == upstreamreq.ErrorModelUnsupported {
		// 明确的模型不存在只淘汰本模型，不提前把 400/404 写给客户端，交给免费池继续选模。
		return upstreamFailureDecision{action: upstreamFailureTryNextKey, errorType: rejection.failure.Reason}
	}
	if a.LogContext.AllowContentPolicyChannelFailover && shouldFailoverToNextChannel(
		body,
		a.ChannelScheduler.GetActiveChannelCountForModel(a.Kind, a.LogContext.Model),
	) {
		return upstreamFailureDecision{
			action:    upstreamFailureTryNextChannel,
			errorType: "content_policy",
		}
	}

	shouldFailover, quotaRelated := ShouldRetryWithNextKey(
		statusCode,
		body,
		a.ConfigManager.GetFuzzyModeEnabledForProtocol(string(a.Kind)),
		a.APIType,
	)
	decision := upstreamFailureDecision{action: upstreamFailureRespond, errorType: rejection.failure.Reason}
	if shouldFailover {
		decision.action = upstreamFailureTryNextKey
		decision.quotaRelated = quotaRelated
	}
	return decision
}

func classifyResponseProcessingError(err error, responseWritten bool) responseProcessingDecision {
	if isClientSideError(err) {
		return responseProcessingDecision{action: responseProcessingClientCancelled}
	}
	var localErr interface{ LocalResponseError() bool }
	if errors.As(err, &localErr) && localErr.LocalResponseError() {
		return responseProcessingDecision{action: responseProcessingLocalFailure}
	}
	if safetyErr := pipeline.ContentSafetyErrorFrom(err); safetyErr != nil {
		return responseProcessingDecision{
			action:    responseProcessingContentSafety,
			safetyErr: safetyErr,
		}
	}
	if hookErr := contentSafetyHookError(err); hookErr != nil {
		return responseProcessingDecision{
			action:  responseProcessingContentSafetyHook,
			hookErr: hookErr,
		}
	}
	// 上游流内失败（response.failed / error 事件）：容量错误按同候选重试处理
	// （与 RetrySameCandidateError 同语义）；其余为真实渠道失败。
	if streamFailed, ok := providers.IsUpstreamStreamFailed(err); ok {
		if streamFailed.Capacity && !responseWritten {
			return responseProcessingDecision{action: responseProcessingRetryCandidate}
		}
		return responseProcessingDecision{action: responseProcessingChannelFailure}
	}
	if isRetrySameCandidateError(err) && !responseWritten {
		return responseProcessingDecision{action: responseProcessingRetryCandidate}
	}
	return responseProcessingDecision{action: responseProcessingChannelFailure}
}

// 失败通知可能触发客户端断开。只保留已经确认的协议、转换或读取故障，不从裸连接错误推断先后。
func hasStreamFailure(err error) bool {
	var event *codec.StreamEventError
	switch {
	case errors.Is(err, codec.ErrStreamIncomplete), errors.Is(err, codec.ErrTruncatedEvent), errors.Is(err, codec.ErrInvalidEvent),
		errors.Is(err, codec.ErrResponseConversion), errors.Is(err, codec.ErrInvalidResponse), types.IsUnsupportedProtocol(err),
		errors.Is(err, codec.ErrEmptyResponse), errors.Is(err, codec.ErrIncompleteResponse),
		errors.Is(err, codec.ErrResponseLimit), errors.Is(err, codec.ErrDecompressedBodyTooLarge), errors.As(err, &event):
		return true
	case errors.Is(err, httpclient.ErrStreamIdleTimeout), errors.Is(err, httpclient.ErrStreamRead):
		return !isClientSideError(err)
	default:
		return false
	}
}

// responseFailureType 不参与重试判定。失败通知的下游写错不能遮住原来的上游错误。
func responseFailureType(err error) string {
	err = responseCause(err)
	if types.IsDownstreamWriteError(err) {
		return "downstream_write"
	}
	if isClientSideError(err) {
		return "client_cancelled"
	}
	if isTransportError(err) {
		return httpclient.BodyErrorType(err, "read_body")
	}
	return httpclient.BodyErrorType(err, "response_processing")
}

func contentSafetyHookError(err error) *pipeline.ContentSafetyHookError {
	var target *pipeline.ContentSafetyHookError
	if errors.As(err, &target) {
		return target
	}
	return nil
}
