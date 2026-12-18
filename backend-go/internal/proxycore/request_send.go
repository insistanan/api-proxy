package proxycore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/logger"
)

var errRequestLog = errors.New("准备上游请求日志失败")

// 发送前读取日志正文也可能返回 EOF，不能据此判定上游地址故障。
func localSendFailureKind(err error) string {
	switch {
	case errors.Is(err, errRequestLog):
		return "request_log"
	case errors.Is(err, httpclient.ErrClientSetup):
		return "configuration_error"
	default:
		return ""
	}
}

// SendRequest 将请求交给 internal/infra/httpclient.Send 发送，并记录业务日志和请求流量。
// 流式请求使用不设整体超时的客户端，通过 context 处理取消，通过 body reader 检查空闲超时。
// apiType 用于标记入口协议的日志；共享准入则使用请求上下文中绑定的实际上游协议。
// 请求超时由入口指定，零表示沿用全局请求超时。渠道许可由选渠方持有。
func SendRequest(req *http.Request, upstream *config.UpstreamConfig, envCfg *config.EnvConfig, isStream bool, apiType string, proxyURL string, requestTimeoutOverride time.Duration) (*http.Response, error) {
	if hasStreamOverride(req, upstream) {
		isStream = upstream.ResolveStreamMode(isStream)
	}
	httpclient.PrepareInferenceHeaders(req, isStream)
	if err := req.Context().Err(); err != nil {
		closeRequestBody(apiType, req)
		return nil, err
	}
	if logger.AttemptIDFromContext(req.Context()) == "" {
		req = req.WithContext(logger.ContextWithAttemptID(req.Context(), logger.NewRequestID()))
	}
	policy := capturePolicy(req.Context(), envCfg)
	req = req.WithContext(logger.ContextWithCapturePolicy(req.Context(), policy))
	if req.URL.Scheme == "https" && upstream.InsecureSkipVerify && policy.Request {
		log.Printf("[%s-Request-TLS] 警告: 正在跳过对 %s 的TLS证书验证", apiType, upstreamreq.RedactURL(req.URL.String()))
	}

	log.Printf("[%s-Request] requestId=%s attemptId=%s %s %s", apiType, logger.RequestIDFromContext(req.Context()), logger.AttemptIDFromContext(req.Context()), req.Method, upstreamreq.RedactURL(req.URL.String()))
	if err := logRequestDetails(req, envCfg, apiType, isStream); err != nil {
		closeRequestBody(apiType, req)
		return nil, fmt.Errorf("%w: %w", errRequestLog, err)
	}

	settings := envCfg.Current()
	requestTimeout := time.Duration(settings.RequestTimeout) * time.Millisecond
	streamIdleTimeout := time.Duration(settings.StreamIdleTimeout) * time.Second
	if requestTimeoutOverride > 0 {
		requestTimeout = requestTimeoutOverride
		// 只有入口单独指定的超时（如生图 partial_images 间隔较长）放宽流式空闲超时；
		// 全局请求超时不放宽，普通流式请求始终按配置判定上游挂起。
		streamIdleTimeout = max(streamIdleTimeout, requestTimeoutOverride)
	}
	var trace networkTrace
	req = trace.attach(req)
	resp, err := httpclient.Send(req, httpclient.SendOptions{
		IsStream:                 isStream,
		Timeout:                  requestTimeout,
		ResponseHeaderTimeout:    time.Duration(settings.ResponseHeaderTimeout) * time.Second,
		ProxyURL:                 proxyURL,
		InsecureSkipVerify:       upstream.InsecureSkipVerify,
		StreamIdleTimeout:        streamIdleTimeout,
		StreamContentIdleTimeout: time.Duration(settings.StreamContentIdleTimeout) * time.Second,
		StreamLabel:              apiType,
		HeadersPrepared:          true,
		ClassifyRateLimit:        true,
	})
	trace.record(req, resp, apiType, proxyURL != "")
	if err != nil {
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{
			RequestID: logger.RequestIDFromContext(req.Context()), AttemptID: logger.AttemptIDFromContext(req.Context()),
			Phase: logger.PhaseUpstreamError, APIType: apiType, Method: req.Method, URL: req.URL.String(), Body: err.Error(), Stream: isStream,
		})
		return nil, err
	}

	if resp != nil && resp.Body != nil {
		requestID := logger.RequestIDFromContext(req.Context())
		if requestID == "" {
			requestID = logger.NewRequestID()
		}
		urlText := ""
		if req.URL != nil {
			urlText = req.URL.String()
		}
		resp.Body = logger.CaptureResponseBody(resp.Body, logger.TrafficLog{
			RequestID:   requestID,
			AttemptID:   logger.AttemptIDFromContext(req.Context()),
			APIType:     apiType,
			Method:      req.Method,
			URL:         urlText,
			StatusCode:  resp.StatusCode,
			Stream:      isStream,
			HeadersJSON: logger.MaskedHeaderJSON(resp.Header),
		}.WithCapturePolicy(policy))
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{
			RequestID: requestID, AttemptID: logger.AttemptIDFromContext(req.Context()), Phase: logger.PhaseUpstreamHeaders,
			APIType: apiType, StatusCode: resp.StatusCode, Stream: isStream,
		})
	}

	return resp, nil
}

// logRequestDetails 记录准备发送给上游的请求。鉴权头会做掩码处理，
// 正文中的脱敏占位符会移除映射 ID，入库时还会省略图片和超大内容。
// 敏感数据检测由内容安全管线负责；调用方根据 settings.gateway 中的开关启用日志。
// 运行日志只输出定位信息，避免正文副本绕过结构化日志的保留期。
func logRequestDetails(req *http.Request, envCfg *config.EnvConfig, apiType string, isStream bool) error {
	policy := capturePolicy(req.Context(), envCfg)
	if policy.BodyState(false) != "" {
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{RequestID: logger.RequestIDFromContext(req.Context()), AttemptID: logger.AttemptIDFromContext(req.Context()), Phase: logger.PhaseUpstreamRequest, APIType: apiType, Method: req.Method, URL: req.URL.String(), Stream: isStream, OriginalBytes: int(max(0, req.ContentLength))})
		return nil
	}
	// 对请求头做敏感信息脱敏
	reqHeaders := make(map[string]string)
	for key, values := range req.Header {
		if len(values) > 0 {
			reqHeaders[key] = values[0]
		}
	}
	maskedReqHeaders := codec.MaskSensitiveHeaders(reqHeaders)
	var (
		reqHeadersJSON []byte
		err            error
	)
	if envCfg.RawLogOutput {
		reqHeadersJSON, err = json.Marshal(maskedReqHeaders)
	} else {
		reqHeadersJSON, err = json.MarshalIndent(maskedReqHeaders, "", "  ")
	}
	if err != nil {
		return fmt.Errorf("编码上游请求头日志失败: %w", err)
	}
	if envCfg.ShouldLog("debug") {
		log.Printf("[%s-Request-Headers] requestId=%s attemptId=%s 请求头已掩码保存到结构化日志", apiType, logger.RequestIDFromContext(req.Context()), logger.AttemptIDFromContext(req.Context()))
	}

	if req.Body != nil {
		var (
			bodyBytes     []byte
			preparedBody  string
			originalBytes int
			truncated     bool
		)
		if req.ContentLength > int64(policy.BodyLimit) {
			// 长度已知的超大正文无需读取；日志不消费实际转发的 reader。
			originalBytes = int(req.ContentLength)
			preparedBody = logbody.OmittedBodyWithLimit(originalBytes, policy.BodyLimit)
			truncated = true
		} else if prepared, ok := pipeline.PreparedRequestBody(req); ok {
			bodyBytes = prepared
			preparedBody, originalBytes, truncated = logbody.PrepareBodyWithLimit(bodyBytes, policy.BodyLimit)
		} else {
			reader := req.Body
			if req.GetBody != nil {
				copyReader, err := req.GetBody()
				if err != nil {
					return fmt.Errorf("获取上游请求日志正文失败: %w", err)
				}
				if copyReader == nil {
					return fmt.Errorf("获取上游请求日志正文失败: GetBody 返回空 reader")
				}
				reader = copyReader
			}
			var err error
			bodyBytes, err = utils.ReadAllWithLimit(reader, -1, int64(policy.BodyLimit))
			if req.GetBody != nil {
				err = errors.Join(err, reader.Close())
			} else {
				// 未提供 GetBody 时回放已消费的前缀，随后继续读原正文；关闭责任不变。
				req.Body = &prefixReadCloser{Reader: io.MultiReader(bytes.NewReader(bodyBytes), reader), Closer: reader}
			}
			if err != nil {
				return fmt.Errorf("读取上游请求正文失败: %w", err)
			}
			if len(bodyBytes) > policy.BodyLimit {
				// 只读取了前缀，不能把其长度冒充原始正文大小。
				preparedBody = logbody.OmittedBodyWithLimit(0, policy.BodyLimit)
				truncated = true
			} else {
				preparedBody, originalBytes, truncated = logbody.PrepareBodyWithLimit(bodyBytes, policy.BodyLimit)
			}
		}
		if envCfg.ShouldLog("debug") {
			log.Printf("[%s-Request-Body] requestId=%s attemptId=%s 原始正文 %d 字节，截断=%t；正文见结构化日志", apiType, logger.RequestIDFromContext(req.Context()), logger.AttemptIDFromContext(req.Context()), originalBytes, truncated)
		}
		requestID := logger.RequestIDFromContext(req.Context())
		urlText := ""
		if req.URL != nil {
			urlText = req.URL.String()
		}
		logger.RecordTrafficContext(req.Context(), logger.TrafficLog{
			RequestID:   requestID,
			AttemptID:   logger.AttemptIDFromContext(req.Context()),
			Stream:      isStream,
			Phase:       logger.PhaseUpstreamRequest,
			APIType:     apiType,
			Method:      req.Method,
			URL:         urlText,
			HeadersJSON: string(reqHeadersJSON),
		}.WithPreparedBody(preparedBody, originalBytes, truncated))
	}
	return nil
}
