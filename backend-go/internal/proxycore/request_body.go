package proxycore

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/logger"
)

// ReadRequestBody 读取并验证请求体大小
// 返回: (bodyBytes, error)
// 如果请求体过大，会自动返回 413 错误并排空剩余数据
func ReadRequestBody(c *ProxyContext, maxBodySize int64) ([]byte, error) {
	bodyBytes, err := utils.ReadAllWithLimit(c.Request.Body, c.Request.ContentLength, maxBodySize)
	if err != nil {
		c.WriteError(http.StatusBadRequest, "REQUEST_BODY_UNREADABLE", "读取请求体失败")
		return nil, err
	}

	if int64(len(bodyBytes)) > maxBodySize {
		// 排空剩余请求体，避免 keep-alive 连接污染
		if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
			log.Printf("[Request-Body] 警告: 排空超限请求体失败: %v", err)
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
