package proxycore

import (
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logger"
)

// 每次构建分配独立观测，兼容重试也不能覆盖上一次 HTTP 失败。
type availabilityObservation struct {
	attemptID          string
	thinkingRepair     string
	startedAt          time.Time
	upstream           *config.UpstreamConfig
	apiKey             string
	kind               string
	model              string
	sentModel          string
	responseModel      *codec.ResponseModelObserver
	sent               bool
	responseHeadersMs  *int64
	upstreamStatusCode int
	recorded           bool
	retryAfterUntil    time.Time
	status             int
	body               string
	evidence           string
}

func currentAvailabilityObservation(c *ProxyContext) *availabilityObservation {
	if c == nil {
		return nil
	}
	return c.State.availability
}

func (a UpstreamAttempt) beginAvailabilityObservation(upstream *config.UpstreamConfig, apiKey string) {
	if previous := currentAvailabilityObservation(a.Context); previous != nil && !previous.recorded && previous.status != 0 {
		previousAttempt := a
		previousAttempt.Upstream = previous.upstream
		previousAttempt.finish(previous.upstream.BaseURL, previous.apiKey, BindRequestLogID(a.Context), previous.startedAt,
			attemptResult{status: attemptFailed, statusCode: previous.status, errorType: "upstream", errorMessage: previous.body, retried: true})
	}
	model := config.ResolveUpstreamModel(a.LogContext.Model, upstream)
	if string(a.Kind) == "images" && upstream.ServiceType == "responses" {
		model = upstream.ResponsesModel
	}
	observation := &availabilityObservation{attemptID: nextAttemptLogID("attempt"), startedAt: time.Now(), upstream: upstream, apiKey: apiKey, kind: string(a.Kind), model: model}
	a.Context.State.availability = observation
	a.Context.Request = a.Context.Request.WithContext(logger.ContextWithAttemptID(a.Context.Request.Context(), observation.attemptID))
	ResetRequestLogFirstToken(a.Context)
}

// 只绑定最终出站请求，避免准备阶段的视觉辅助调用被当成本候选已经发送。
func (a UpstreamAttempt) observeAvailabilityRequest(req *http.Request) *http.Request {
	observation := currentAvailabilityObservation(a.Context)
	if observation == nil {
		return req
	}
	ctx := httpclient.WithSendObserver(req.Context(), func() {
		observation.sent = true
		if a.Context.State.sawRateLimit {
			log.Printf("[%s-RateLimit] 限流后重新获得准入并发送请求 requestId=%s attemptId=%s", a.APIType, RequestLogID(a.Context), observation.attemptID)
		}
		if a.observesModels() {
			observation.sentModel = sentUpstreamModel(req, observation.upstream.ServiceType)
		}
		a.captureCacheKeepalive(req, observation)
	})
	ctx = httpclient.WithResponseHeadersObserver(ctx, func(elapsed time.Duration) {
		milliseconds := elapsed.Milliseconds()
		observation.responseHeadersMs = &milliseconds
	})
	return req.WithContext(ctx)
}

func (a UpstreamAttempt) observeAvailabilityResponse(resp *http.Response) {
	if observation := currentAvailabilityObservation(a.Context); observation != nil {
		if resp != nil {
			// 秒数从响应头到达时起算，后续读取正文不能延长上游要求的等待。
			observation.retryAfterUntil, _ = upstreamreq.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			observation.upstreamStatusCode = resp.StatusCode
		}
	}
}

func (a UpstreamAttempt) rememberAvailabilityFailure(resp *http.Response, body []byte) {
	if observation := currentAvailabilityObservation(a.Context); observation != nil {
		observation.status = resp.StatusCode
		observation.body = string(body)
	}
}

func availabilitySample(c *ProxyContext, success bool, status int, errorType, message string) *availability.Sample {
	observation := currentAvailabilityObservation(c)
	if observation == nil || !observation.sent || observation.upstream.ID == "" || observation.model == "" {
		return nil
	}
	identity := observation.upstream.RequestIdentity(observation.apiKey)
	if observation.evidence != "" {
		message = observation.evidence
	} else if observation.status == http.StatusTooManyRequests {
		// 429 的日志只保留决策摘要，可用性仍按完整的结构化错误分类。
		message = observation.body
	}
	outcome, reason := availability.Classify(success, status, errorType, message)
	sample := &availability.Sample{Kind: observation.kind, ChannelID: observation.upstream.ID, Model: observation.model, CandidateID: identity.Fingerprint(), Outcome: outcome, Reason: reason}
	if reason == availability.ModelCapacity && !observation.retryAfterUntil.IsZero() {
		sample.CooldownUntil = observation.retryAfterUntil.UnixMilli()
	}
	return sample
}
