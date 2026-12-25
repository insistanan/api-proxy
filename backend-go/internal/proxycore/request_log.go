// 请求日志采集：读取与解压入站正文、请求生命周期、流量日志策略与响应摘要。

package proxycore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/logger"
)

const maxOversizedBodyDrainBytes = 64 << 10

// ReadRequestBody 读取并验证请求体大小，超限时只尝试排空已知的小尾部。
func ReadRequestBody(c *ProxyContext, maxBodySize int64) ([]byte, error) {
	bodyBytes, err := utils.ReadAllWithLimit(c.Request.Body, c.Request.ContentLength, maxBodySize)
	if err != nil {
		c.WriteError(http.StatusBadRequest, "REQUEST_BODY_UNREADABLE", "读取请求体失败")
		return nil, err
	}

	if int64(len(bodyBytes)) > maxBodySize {
		// HTTP/2 由服务端结束当前流，不能发送 Connection 头。
		if c.Request.ProtoMajor == 1 && !drainOversizedBody(c, int64(len(bodyBytes))) {
			c.Header("Connection", "close")
		}
		c.WriteError(http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE", fmt.Sprintf("请求体过大，最大 %d MB", maxBodySize/1024/1024))
		return nil, fmt.Errorf("request body too large")
	}

	// 检测入站压缩请求体（例如 Codex Desktop 在登录态发送的 zstd 压缩体）
	contentEncoding := codec.GetContentEncoding(c.Request.Header)
	if contentEncoding != "" {
		if !codec.IsSupportedContentEncoding(contentEncoding) {
			log.Printf("[Request-Decompress] 警告: 不支持的请求 Content-Encoding: %s", contentEncoding)
			c.WriteError(http.StatusBadRequest, "UNSUPPORTED_CONTENT_ENCODING", fmt.Sprintf("不支持的请求 Content-Encoding: %s", contentEncoding))
			return nil, fmt.Errorf("unsupported request content-encoding: %s", contentEncoding)
		}

		decompressedBytes, wasDecompressed, decompressErr := codec.DecompressBodyWithLimit(contentEncoding, bodyBytes, maxBodySize)
		if decompressErr != nil {
			if errors.Is(decompressErr, codec.ErrDecompressedBodyTooLarge) {
				log.Printf("[Request-Decompress] 警告: 请求体解压后超过大小上限 (%d MB)", maxBodySize/1024/1024)
				c.WriteError(http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE", fmt.Sprintf("请求体解压后过大，最大 %d MB", maxBodySize/1024/1024))
				return nil, decompressErr
			}
			log.Printf("[Request-Decompress] 警告: 解压请求体失败 (%s): %v", contentEncoding, decompressErr)
			c.WriteError(http.StatusBadRequest, "REQUEST_BODY_DECOMPRESS_FAILED", fmt.Sprintf("解压请求体失败 (%s): %v", contentEncoding, decompressErr))
			return nil, decompressErr
		}

		if wasDecompressed {
			bodyBytes = decompressedBytes
			// 剥除失真的实体头，后续转发层基于解压后的明文 JSON 处理
			upstreamreq.StripEntityHeadersForRebuiltBody(c.Request.Header)
			c.Request.ContentLength = int64(len(bodyBytes))
		}
	}

	// 恢复请求体供后续使用
	upstreamreq.SetBufferedBody(c.Request, bodyBytes)
	return bodyBytes, nil
}

// 排空仅用于复用 HTTP/1 连接，不能为了等最后几个字节无限推迟 413。
func drainOversizedBody(c *ProxyContext, consumed int64) bool {
	remaining := c.Request.ContentLength - consumed
	if remaining == 0 {
		return true
	}
	controller, ok := c.Writer.(interface{ SetReadDeadline(time.Time) error })
	if !ok {
		return false
	}
	// net/http 在 handler 返回后仍会 Close 入站正文并尝试排空。放弃复用时
	// 立即截止读取，避免未知长度或大尾部在收尾阶段继续占着连接。
	canDrain := remaining > 0 && remaining <= maxOversizedBodyDrainBytes
	deadline := time.Now()
	if canDrain {
		deadline = deadline.Add(100 * time.Millisecond)
	}
	if err := controller.SetReadDeadline(deadline); err != nil {
		if !errors.Is(err, http.ErrNotSupported) {
			log.Printf("[Request-Body] 设置排空时限失败: %v", err)
		}
		return false
	}
	if !canDrain {
		return false
	}
	n, err := io.CopyN(io.Discard, c.Request.Body, remaining)
	if err != nil {
		log.Printf("[Request-Body] 排空超限请求体失败: %v", err)
		return false
	}
	if err := controller.SetReadDeadline(time.Time{}); err != nil {
		log.Printf("[Request-Body] 清除排空时限失败: %v", err)
		return false
	}
	return n == remaining
}

// SameBodySlice 只比较不可变正文的起点和长度；正文改写必须分配新切片。
func SameBodySlice(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// RestoreRequestBody 恢复请求体供后续使用
func RestoreRequestBody(c *ProxyContext, bodyBytes []byte) {
	upstreamreq.SetBufferedBody(c.Request, bodyBytes)
}

// LogOriginalRequest 记录原始请求信息
func LogOriginalRequest(c *ProxyContext, bodyBytes []byte, envCfg *config.EnvConfig, apiType string) {
	policy := bindCapturePolicy(c, envCfg)
	if policy.BodyState(false) != "" {
		logger.RecordTrafficContext(c.Request.Context(), logger.TrafficLog{RequestID: BindRequestLogID(c), Phase: logger.PhaseClientRequest, APIType: apiType, Method: c.Request.Method, URL: c.Request.URL.Path, OriginalBytes: len(bodyBytes)})
		return
	}

	requestID := BindRequestLogID(c)
	log.Printf("[Request-Receive] requestId=%s 收到%s请求: %s %s", requestID, apiType, c.Request.Method, c.Request.URL.Path)
	preparedBody, originalBytes, truncated := logbody.PrepareBodyWithLimit(bodyBytes, policy.BodyLimit)
	if state := requestLifecycle(c); state != nil {
		state.Context = logger.ContextHead(logger.AnalyzeContext(logger.TrafficLog{Phase: logger.PhaseClientRequest, Body: preparedBody, Truncated: truncated}))
	}

	if envCfg.ShouldLog("debug") {
		log.Printf("[Request-OriginalBody] requestId=%s 原始正文 %d 字节，截断=%t；正文见结构化日志", requestID, originalBytes, truncated)
	}

	maskedHeaders := make(map[string]string, len(c.Request.Header))
	for key, values := range c.Request.Header {
		if len(values) > 0 {
			maskedHeaders[key] = codec.MaskSensitiveHeaderValue(key, values[0])
		}
	}
	var headersJSON []byte
	if envCfg.RawLogOutput {
		headersJSON = codec.MustMarshal(maskedHeaders)
	} else {
		headersJSON = codec.MustMarshalIndent(maskedHeaders, "", "  ")
	}
	if envCfg.ShouldLog("debug") {
		log.Printf("[Request-OriginalHeaders] requestId=%s 请求头已掩码保存到结构化日志", requestID)
	}

	logger.RecordTrafficContext(c.Request.Context(), logger.TrafficLog{
		RequestID:   requestID,
		Phase:       logger.PhaseClientRequest,
		APIType:     apiType,
		Method:      c.Request.Method,
		URL:         c.Request.URL.Path,
		HeadersJSON: string(headersJSON),
	}.WithPreparedBody(preparedBody, originalBytes, truncated))
	if truncated && len(bodyBytes) > policy.BodyLimit {
		structuredBody, err := logbody.PrepareStructuredRequest(bodyBytes)
		if err != nil {
			log.Printf("[Request-Log] requestId=%s 提取结构化输入失败: %v", requestID, err)
			return
		}
		if len(structuredBody) > policy.BodyLimit {
			log.Printf("[Request-Log] requestId=%s 结构化摘要超过配置的 %d 字节上限，未保存摘要", requestID, policy.BodyLimit)
			return
		}
		if state := requestLifecycle(c); state != nil {
			state.Context = logger.ContextHead(logger.AnalyzeContext(logger.TrafficLog{Phase: logger.PhaseClientInput, Body: structuredBody}))
		}
		logger.RecordTrafficContext(c.Request.Context(), logger.TrafficLog{
			RequestID: requestID, Phase: logger.PhaseClientInput, APIType: apiType, BodyState: "summary",
		}.WithPreparedBody(structuredBody, originalBytes, false))
	}
}

func BindRequestLogID(c *ProxyContext) string {
	if c == nil {
		return logger.NewRequestID()
	}
	if c.State.RequestID == "" {
		c.State.RequestID = logger.RequestIDFromContext(c.Request.Context())
		if c.State.RequestID == "" {
			c.State.RequestID = logger.NewRequestID()
		}
	}
	c.Request = c.Request.WithContext(logger.ContextWithRequestID(c.Request.Context(), c.State.RequestID))
	return c.State.RequestID
}

func AttachRequestLogID(c *ProxyContext, req *http.Request) *http.Request {
	if req == nil {
		return req
	}
	requestID := RequestLogID(c)
	if requestID == "" {
		return req
	}
	ctx := logger.ContextWithRequestID(req.Context(), requestID)
	if c != nil && c.Request != nil {
		ctx = logger.ContextWithAttemptID(ctx, logger.AttemptIDFromContext(c.Request.Context()))
		if policy, ok := logger.CapturePolicyFromContext(c.Request.Context()); ok {
			ctx = logger.ContextWithCapturePolicy(ctx, policy)
		}
	}
	return req.WithContext(ctx)
}

func RequestLogID(c *ProxyContext) string {
	if c == nil {
		return ""
	}
	if c.State.RequestID != "" {
		return c.State.RequestID
	}
	if c.Request != nil {
		return logger.RequestIDFromContext(c.Request.Context())
	}
	return ""
}

func newRequestLifecycle(c *ProxyContext, body []byte, start time.Time) *logger.RequestLifecycle {
	state := &logger.RequestLifecycle{
		Client:    c.Request.UserAgent(),
		BootID:    logger.Default().BootID(),
		StartedAt: start.UnixMilli(),
	}
	if body != nil {
		digest := sha256.Sum256(body)
		state.RequestHash = hex.EncodeToString(digest[:])
	}
	c.State.lifecycle = state
	c.State.startedAt = start
	return state
}

func requestLifecycle(c *ProxyContext) *logger.RequestLifecycle {
	if c == nil {
		return nil
	}
	return c.State.lifecycle
}

func recordRequestLifecycle(c *ProxyContext, env *config.EnvConfig, apiType, phase string, state *logger.RequestLifecycle) {
	if logger.Default() == nil {
		return
	}
	policy := bindCapturePolicy(c, env)
	snapshot := *state
	if policy.BodyState(false) != "" {
		snapshot.PromptPreview, snapshot.Context = "", nil
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		log.Printf("[Request-Log] 编码请求生命周期失败: %v", err)
		return
	}
	logger.RecordTraffic(logger.TrafficLog{
		RequestID: RequestLogID(c), Phase: phase, APIType: apiType,
		StatusCode: state.StatusCode, Body: string(payload), Stream: state.Stream,
	})
}

func finishRequestLifecycle(c *ProxyContext, env *config.EnvConfig, apiType string, state *logger.RequestLifecycle) {
	// 通知流式失败后客户端断开，不能反过来把已记录的交付故障改成主动取消。
	deliveryFailed := state.ErrorType == "downstream_write" || (c.Writer.Written() && state.Status == "failed" && state.ErrorType != "")
	if err := c.Request.Context().Err(); err != nil && state.Status != "completed" && !deliveryFailed {
		state.Status = "cancelled"
		state.ErrorType = "client_cancelled"
		state.ErrorMessage = err.Error()
	} else if c.Writer.Status() >= http.StatusBadRequest {
		if state.Status != "blocked" {
			state.Status = "failed"
		}
		if state.StatusCode == 0 {
			state.StatusCode = c.Writer.Status()
		}
		if state.ErrorType == "" {
			state.ErrorType = "local_response"
			state.ErrorMessage = fmt.Sprintf("网关返回 HTTP %d，未记录更具体的终止原因", c.Writer.Status())
		}
	} else if state.Status == "" {
		// 未写回任何响应且没有尝试结果，不能用 HTTP 的默认 200 冒充完成。
		if c.Writer.Written() {
			state.Status = "completed"
		} else {
			state.Status = "interrupted"
			state.ErrorType = "missing_response"
			state.ErrorMessage = "网关处理结束但没有交付响应或记录上游结果"
		}
	}
	if c.Writer.Written() {
		state.ClientStatusCode = c.Writer.Status()
		if state.StatusCode == 0 {
			state.StatusCode = state.ClientStatusCode
		}
	}
	state.EndedAt = time.Now().UnixMilli()
	if !c.State.startedAt.IsZero() {
		duration := time.Since(c.State.startedAt).Milliseconds()
		state.DurationMs = &duration
	}
	recordRequestLifecycle(c, env, apiType, logger.PhaseRequestEnd, state)
}

func LogResponseDetails(resp *http.Response, body []byte, envCfg *config.EnvConfig, apiType string) {
	ctx := context.Background()
	if resp.Request != nil {
		ctx = resp.Request.Context()
	}
	policy := capturePolicy(ctx, envCfg)
	if policy.BodyState(true) != "" || !envCfg.ShouldLog("debug") {
		return
	}
	log.Printf("[%s-Response] requestId=%s attemptId=%s 状态=%d 正文=%d 字节；正文与响应头见结构化日志", apiType, logger.RequestIDFromContext(ctx), logger.AttemptIDFromContext(ctx), resp.StatusCode, len(body))
}

func capturePolicy(ctx context.Context, env *config.EnvConfig) logger.CapturePolicy {
	if policy, ok := logger.CapturePolicyFromContext(ctx); ok {
		return policy
	}
	current := env.Current()
	mode, limit := current.LogCaptureMode, current.LogBodyLimitKB*1024
	// 零值字段（如手工构造的 EnvConfig）回落到默认采集模式与正文上限。
	if mode == "" {
		mode = "bounded"
	}
	if limit == 0 {
		limit = logbody.MaxBodyBytes
	}
	return logger.CapturePolicy{Request: current.EnableRequestLogs, Response: current.EnableResponseLogs, Mode: mode, BodyLimit: limit, Paused: logger.Default().BodyCapturePaused()}
}

func bindCapturePolicy(c *ProxyContext, env *config.EnvConfig) logger.CapturePolicy {
	policy := capturePolicy(c.Request.Context(), env)
	c.Request = c.Request.WithContext(logger.ContextWithCapturePolicy(c.Request.Context(), policy))
	return policy
}

// RequestLogEnv 返回固定副本，防止正文绕过 metadata / budget 策略进入运行日志。
func RequestLogEnv(c *ProxyContext, env *config.EnvConfig) *config.EnvConfig {
	current := env.Snapshot()
	policy := capturePolicy(c.Request.Context(), env)
	current.EnableRequestLogs = policy.BodyState(false) == ""
	current.EnableResponseLogs = policy.BodyState(true) == ""
	current.LogCaptureMode = policy.Mode
	current.LogBodyLimitKB = policy.BodyLimit / 1024
	return current
}
