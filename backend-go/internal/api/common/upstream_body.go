package common

import (
	"fmt"
	"io"
	"net/http"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
)

// ReadDecodedUpstreamBody 读取非流式上游正文，并在存在受支持的 Content-Encoding 时解压。
// 解压成功后移除会与明文正文失真的实体头；读取失败、超限和其他解码失败原样返回，
// 不写 HTTP 响应，由各协议入口按自己的错误信封处理。本函数不关闭 resp.Body。
func ReadDecodedUpstreamBody(resp *http.Response, maximumBytes int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("读取上游响应缺少响应体")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取上游响应失败: %w", err)
	}
	decoded, changed, err := codec.DecompressResponseBodyIfNeeded(resp, body, maximumBytes)
	if err != nil {
		return nil, err
	}
	if changed {
		body = decoded
		upstreamreq.StripEntityHeadersForRebuiltBody(resp.Header)
	}
	return body, nil
}
