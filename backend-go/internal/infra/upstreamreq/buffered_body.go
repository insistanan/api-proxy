package upstreamreq

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
)

// ImmutableBytesBody 表示底层持有只读字节切片的 HTTP 正文包装。
// 实现方只在未消费完毕的可靠状态下返回 (remainingBytes, true)；调用方不得修改返回切片。
type ImmutableBytesBody interface {
	ImmutableBytes() ([]byte, bool)
}

// bufferedBody 只包装已经读入的不可变请求字节，不额外持有请求上下文。
type bufferedBody struct {
	*bytes.Reader
	data []byte
}

func (*bufferedBody) Close() error { return nil }

func (b *bufferedBody) ImmutableBytes() ([]byte, bool) {
	if b == nil || b.Reader == nil {
		return nil, false
	}
	return b.data[len(b.data)-b.Len():], true
}

// NewImmutableBody 将只读字节切片包装为可识别的不可变 ReadCloser（用于响应嗅探回放等）。
func NewImmutableBody(body []byte) io.ReadCloser {
	return &bufferedBody{Reader: bytes.NewReader(body), data: body}
}

// BodyImmutableBytes 从任意 io.ReadCloser 中借用未消费的不可变字节切片，不推进读取位置。
func BodyImmutableBytes(body io.ReadCloser) ([]byte, bool) {
	if body == nil {
		return nil, false
	}
	ib, ok := body.(ImmutableBytesBody)
	if !ok {
		return nil, false
	}
	return ib.ImmutableBytes()
}

// SetBufferedBody 恢复本地请求正文；调用方发布后不得修改 body。
// 此操作不改写实体头，上游发送仍由协议构建器决定长度和 GetBody。
func SetBufferedBody(req *http.Request, body []byte) {
	req.Body = &bufferedBody{Reader: bytes.NewReader(body), data: body}
}

// BufferedBytes 借用尚未消费的不可变正文，不替换或关闭原 reader。
func BufferedBytes(req *http.Request) ([]byte, bool) {
	if req == nil || req.Body == nil {
		return nil, false
	}
	return BodyImmutableBytes(req.Body)
}

// ReadBufferedBody 读取并恢复当前未消费的正文，返回字节只供读取。
// 对实现 ImmutableBytesBody 的包装（如 bufferedBody、已校验安全正文）直接借用切片而不破坏原包装；
// 仅在普通 reader 或已被部分消费的缓冲上重建 bufferedBody。
func ReadBufferedBody(req *http.Request) ([]byte, error) {
	if req == nil || req.Body == nil {
		return nil, fmt.Errorf("读取请求体失败: 请求或正文为空")
	}
	if body, ok := BufferedBytes(req); ok {
		if buffered, isBuf := req.Body.(*bufferedBody); isBuf && buffered.Len() != len(buffered.data) {
			SetBufferedBody(req, body)
		}
		return body, nil
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	SetBufferedBody(req, body)
	return body, nil
}

// SetReplayableBody keeps the original send and later retries on the same final payload.
func SetReplayableBody(req *http.Request, body []byte) {
	req.Body = NewImmutableBody(body)
	req.GetBody = func() (io.ReadCloser, error) { return NewImmutableBody(body), nil }
	req.ContentLength = int64(len(body))
	req.Header.Del("Content-Length")
}
