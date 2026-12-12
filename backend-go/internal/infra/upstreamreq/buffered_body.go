package upstreamreq

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
)

// bufferedBody 只包装已经读入的不可变请求字节，不额外持有请求上下文。
type bufferedBody struct {
	*bytes.Reader
	data []byte
}

func (*bufferedBody) Close() error { return nil }

// SetBufferedBody 恢复本地请求正文；调用方发布后不得修改 body。
// 此操作不改写实体头，上游发送仍由协议构建器决定长度和 GetBody。
func SetBufferedBody(req *http.Request, body []byte) {
	req.Body = &bufferedBody{Reader: bytes.NewReader(body), data: body}
}

// BufferedBytes 借用尚未消费的不可变正文，不替换或关闭原 reader。
func BufferedBytes(req *http.Request) ([]byte, bool) {
	buffered, ok := req.Body.(*bufferedBody)
	if !ok {
		return nil, false
	}
	return buffered.data[len(buffered.data)-buffered.Len():], true
}

// ReadBufferedBody 读取并恢复当前未消费的正文，返回字节只供读取。
// 只对自身包装的不可变正文复用切片，其他 reader 的错误仍显式返回。
func ReadBufferedBody(req *http.Request) ([]byte, error) {
	if req == nil || req.Body == nil {
		return nil, fmt.Errorf("读取请求体失败: 请求或正文为空")
	}
	body, ok := BufferedBytes(req)
	if !ok {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
	}
	SetBufferedBody(req, body)
	return body, nil
}

// SetReplayableBody keeps the original send and later retries on the same final payload.
func SetReplayableBody(req *http.Request, body []byte) {
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	req.ContentLength = int64(len(body))
	req.Header.Del("Content-Length")
}
