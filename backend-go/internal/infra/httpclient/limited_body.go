package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/sse"
)

// ReadLimitedBody 读取至多 maxBytes 字节的响应体，超限时返回错误而不是截断。
func ReadLimitedBody(reader io.Reader, contentLength, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errors.New("响应大小限制无效")
	}
	body, err := utils.ReadAllWithLimit(reader, contentLength, maxBytes)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("响应超过 %d MB", maxBytes/(1<<20))
	}
	return body, nil
}

// ReadRejectionType 仅供原本按 HTTP 状态直接返回的辅助调用记录原因。调用方仍负责关闭正文，
// stopRequest 只取消本次 HTTP 请求。观测预算不足时保留 HTTP 分类，不用半截正文猜测业务码。
func ReadRejectionType(ctx context.Context, resp *http.Response, stopRequest context.CancelFunc) string {
	const limit = 64 << 10
	if ctx.Err() != nil || resp.ContentLength > limit || sse.IsEventStreamContentType(resp.Header.Get("Content-Type")) {
		return upstreamreq.ResponseErrorType(resp.StatusCode, nil)
	}
	timer := time.AfterFunc(250*time.Millisecond, stopRequest)
	body, err := utils.ReadAllWithLimit(resp.Body, resp.ContentLength, limit)
	// 准入层取消时会关闭正文，Read 可能只返回关闭错误。检查调用方的 ctx，不能用正文关闭后也会取消的传输层 context。
	if !timer.Stop() || ctx.Err() != nil || len(body) > limit || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return upstreamreq.ResponseErrorType(resp.StatusCode, nil)
	}
	if err != nil {
		return BodyErrorType(err, "read_body")
	}
	encoding := codec.ContentEncodingWithGzipSniff(resp.Header, body)
	body, _, err = codec.DecompressBodyWithLimit(encoding, body, limit)
	if errors.Is(err, codec.ErrDecompressedBodyTooLarge) {
		return upstreamreq.ResponseErrorType(resp.StatusCode, nil)
	}
	if err != nil {
		return BodyErrorType(err, "decode_response")
	}
	return upstreamreq.ResponseErrorType(resp.StatusCode, body)
}
