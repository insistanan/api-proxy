package common

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

// ReadProxyJSON shares the non-streaming body budget and logging while preserving each client's error envelope.
func ReadProxyJSON(c *gin.Context, resp *http.Response, env *config.EnvConfig, start time.Time, protocol string) ([]byte, error) {
	body, err := ReadDecodedUpstreamBody(resp, env.Current().MaxRequestBodySize)
	if err != nil {
		message, reason := "Failed to decode upstream response", "解码上游响应体失败"
		if protocol != "Chat" && protocol != "Gemini" && errors.Is(err, codec.ErrDecompressedBodyTooLarge) {
			message, reason = "Decompressed response body too large", "解压响应体超过大小限制"
		}
		log.Printf("[%s-Response] 错误: %s: %v", protocol, reason, err)
		if protocol == "Gemini" {
			c.JSON(http.StatusBadGateway, types.GeminiError{Error: types.GeminiErrorDetail{
				Code: http.StatusBadGateway, Message: message, Status: "UNAVAILABLE",
			}})
		} else {
			c.JSON(http.StatusBadGateway, gin.H{"error": message})
		}
		return nil, err
	}
	codec.ObserveUpstreamJSON(c.Request.Context(), body)
	if env.Current().EnableResponseLogs {
		log.Printf("[%s-Timing] 响应完成: %dms, 状态: %d", protocol, time.Since(start).Milliseconds(), resp.StatusCode)
		if protocol != "Gemini" {
			proxycore.LogResponseDetails(resp, body, env, protocol)
		}
	}
	return body, nil
}

// ReadDecodedUpstreamBody 读取非流式上游正文，并在存在受支持的 Content-Encoding 时解压。
// 解压成功后移除会与明文正文失真的实体头；读取失败、超限和其他解码失败原样返回，
// 不写 HTTP 响应，由各协议入口按自己的错误信封处理。本函数不关闭 resp.Body。
// 原始读取与解压输出共用 maximumBytes 预算：未压缩响应超限时同样中止，
// 避免无 Content-Encoding 的超大响应绕过限额占满内存。
func ReadDecodedUpstreamBody(resp *http.Response, maximumBytes int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("%w：缺少响应体", codec.ErrResponseRead)
	}
	if maximumBytes <= 0 {
		return nil, codec.ErrDecompressedBodyTooLarge
	}
	var (
		body []byte
		err  error
	)
	// 上游嗅探阶段已整包读入并包装为不可变响应体时直接复用，避免整包二次拷贝。
	if immutable, ok := upstreamreq.BodyImmutableBytes(resp.Body); ok {
		body = immutable
	} else {
		// 预读 maximumBytes+1 字节即可判断是否超限，不会把超额响应体整块读进内存。
		body, err = utils.ReadAllWithLimit(resp.Body, resp.ContentLength, maximumBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", codec.ErrResponseRead, err)
		}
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
