package httpclient

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"runtime"
	"strings"
	"syscall"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

// ContextFailure 用于有独立期限的内部调用，区分主动取消和等候上游时耗尽预算。
func ContextFailure(ctxErr error, upstreamStatus int) (status, reason string) {
	if errors.Is(ctxErr, context.Canceled) {
		return "cancelled", "client_cancelled"
	}
	if upstreamStatus != 0 {
		return "failed", BodyErrorType(ctxErr, "read_response")
	}
	return "failed", SendErrorType(ctxErr)
}

// SendErrorType 解释尚未取得响应头的失败，不决定能否重发请求。
func SendErrorType(err error) string {
	var budget responseHeaderTimeoutError
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	switch {
	case errors.Is(err, ErrClientSetup):
		return "configuration_error"
	case errors.Is(err, upstreamcontrol.ErrQueueFull):
		return "queue_full"
	case errors.Is(err, upstreamcontrol.ErrQueueTimeout):
		return "queue_timeout"
	case errors.Is(err, upstreamcontrol.ErrCooldown):
		return "queue_cooldown"
	case errors.Is(err, upstreamcontrol.ErrRemoved):
		return "candidate_removed"
	case errors.Is(err, upstreamcontrol.ErrBackgroundBusy):
		return "background_busy"
	case errors.Is(err, upstreamcontrol.ErrSkipped):
		return "local_admission"
	case errors.Is(err, context.Canceled):
		return "client_cancelled"
	case errors.As(err, &budget):
		switch budget.phase {
		case headerPhaseDNS:
			return "dns_timeout"
		case headerPhaseTLS:
			return "tls_handshake_timeout"
		case headerPhaseGetConn:
			return "connect_timeout"
		case headerPhaseUpload:
			return "upload_timeout"
		default:
			return "response_header_timeout"
		}
	case errors.As(err, &cert):
		return "tls_certificate"
	case errors.Is(err, errProxyTLS):
		if IsTimeout(err) {
			return "tls_handshake_timeout"
		}
		return "tls_handshake"
	case errors.As(err, &record):
		return "tls_handshake"
	case errors.As(err, &op) && op.Op == "proxyconnect":
		return "proxy_connect"
	case errors.As(err, &dns) && (op == nil || errors.Is(op, dns)):
		if dns.Timeout() {
			return "dns_timeout"
		}
		return "dns_error"
	case op != nil && op.Op == "dial":
		if op.Timeout() {
			return "connect_timeout"
		}
		return "connect_failed"
	case isConnectionReset(err):
		return "connection_reset"
	case op != nil && op.Op == "write":
		if op.Timeout() {
			return "upload_timeout"
		}
		return "upload_failed"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection_closed"
	}
	if IsTimeout(err) {
		// net/http 的这两个超时类型未导出。只比对标准库底层错误，不匹配 URL、上游正文或任意子串。
		var requestErr *url.Error
		if errors.As(err, &requestErr) && requestErr.Err != nil {
			switch requestErr.Err.Error() {
			case "net/http: TLS handshake timeout":
				return "tls_handshake_timeout"
			case "net/http: timeout awaiting response headers":
				return "response_header_timeout"
			}
		}
		return "request_timeout"
	}
	return "send_failed"
}

func isConnectionReset(err error) bool {
	// Windows 的 socket 使用 Winsock WSAECONNRESET，而非 POSIX errno。
	const wsaConnReset = syscall.Errno(10054)
	return errors.Is(err, syscall.ECONNRESET) || runtime.GOOS == "windows" && errors.Is(err, wsaConnReset)
}

// IsClientDisconnect 判断写入错误是否由客户端主动断开引起（兼容 POSIX 和 Windows Winsock 错误码）。
func IsClientDisconnect(err error) bool {
	if err == nil {
		return false
	}
	if isConnectionReset(err) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset")
}

// IsTimeout 同时识别调用期限和传输层超时，不能只看最外层 net.Error。
func IsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// url.Error.Timeout 只检查直接子错误，双栈拨号的组合错误还要看首选地址。
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout()
}

// BodyErrorType 只在响应失败后调用。协议完成信号和帧边界比共有的 unexpected EOF 更具体。
func BodyErrorType(err error, fallback string) string {
	var event *codec.StreamEventError
	var envelope *codec.ResponseEnvelopeError
	var syntax *json.SyntaxError
	var field *json.UnmarshalTypeError
	switch {
	case errors.Is(err, codec.ErrResponseLimit), errors.Is(err, codec.ErrDecompressedBodyTooLarge):
		return "response_too_large"
	case errors.Is(err, codec.ErrEmptyResponse):
		return "empty_response"
	case errors.Is(err, codec.ErrIncompleteResponse):
		return "incomplete_response"
	case errors.Is(err, codec.ErrModelCapacity):
		return "model_capacity"
	case errors.As(err, &envelope):
		return upstreamreq.ResponseErrorType(200, envelope.Payload)
	case types.IsUnsupportedProtocol(err):
		// 合法的上游扩展无法跨协议表示，不是事件损坏。
		return "response_conversion"
	case errors.Is(err, codec.ErrInvalidEvent):
		return "sse_invalid"
	case errors.As(err, &event):
		return upstreamreq.ResponseErrorType(0, []byte(event.Payload))
	case errors.Is(err, ErrStreamIdleTimeout):
		return "stream_idle_timeout"
	case errors.Is(err, codec.ErrTruncatedEvent):
		return "sse_truncated"
	case errors.Is(err, codec.ErrStreamIncomplete):
		return "stream_incomplete"
	case errors.Is(err, codec.ErrUnsupportedContentEncoding):
		return "unsupported_encoding"
	case errors.Is(err, codec.ErrUnexpectedFormat):
		return "unexpected_response_format"
	case isConnectionReset(err):
		return "connection_reset"
	case IsTimeout(err):
		return "response_read_timeout"
	case errors.Is(err, ErrStreamRead):
		return "stream_read_failed"
	case errors.Is(err, codec.ErrResponseDecode), errors.Is(err, gzip.ErrHeader), errors.Is(err, gzip.ErrChecksum):
		return "decode_response"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "response_truncated"
	case errors.Is(err, codec.ErrResponseRead):
		return "read_body"
	case errors.Is(err, codec.ErrInvalidResponse), errors.As(err, &syntax), errors.As(err, &field):
		return "invalid_response"
	case errors.Is(err, codec.ErrResponseConversion):
		return "response_conversion"
	default:
		return fallback
	}
}
