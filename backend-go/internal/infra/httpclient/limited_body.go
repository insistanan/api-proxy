package httpclient

import (
	"errors"
	"fmt"
	"io"

	"insistanan/api-proxy/internal/infra/utils"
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
