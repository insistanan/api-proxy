package common

import (
	"fmt"
	"net/http"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
)

// ReadDecodedUpstreamBody 读取非流式上游正文，并在存在受支持的 Content-Encoding 时解压。
// 解压成功后移除会与明文正文失真的实体头；读取失败、超限和其他解码失败原样返回，
// 不写 HTTP 响应，由各协议入口按自己的错误信封处理。本函数不关闭 resp.Body。
// 原始读取与解压输出共用 maximumBytes 预算：未压缩响应超限时同样中止，
// 避免无 Content-Encoding 的超大响应绕过限额占满内存。
func ReadDecodedUpstreamBody(resp *http.Response, maximumBytes int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("读取上游响应缺少响应体")
	}
	if maximumBytes <= 0 {
		return nil, codec.ErrDecompressedBodyTooLarge
	}
	// 预读 maximumBytes+1 字节即可判断是否超限，不会把超额响应体整块读进内存。
	body, err := utils.ReadAllWithLimit(resp.Body, resp.ContentLength, maximumBytes)
	if err != nil {
		return nil, fmt.Errorf("读取上游响应失败: %w", err)
	}
	if int64(len(body)) > maximumBytes {
		return nil, codec.ErrDecompressedBodyTooLarge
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
