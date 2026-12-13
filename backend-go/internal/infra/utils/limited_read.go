package utils

import (
	"bytes"
	"io"
)

// ReadAllWithLimit 读取 reader 至多 limit+1 字节；是否超限由调用方按长度判断。
// contentLength 已知时按 min(contentLength, limit)+1 预分配：io.ReadAll 从 512B
// 起倍增扩容，按 Content-Length 一次分配可减少大正文的反复拷贝。
func ReadAllWithLimit(reader io.Reader, contentLength, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	if contentLength > 0 {
		buf.Grow(int(min(contentLength, limit)) + bytes.MinRead)
	} else if limit >= 4096 {
		buf.Grow(4096)
	}
	if _, err := buf.ReadFrom(io.LimitReader(reader, limit+1)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
