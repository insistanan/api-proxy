package proxycore

import (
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
