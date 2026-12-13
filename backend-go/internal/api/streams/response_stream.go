package streams

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

// IsEventStreamResponse 判断上游是否返回 SSE。
func IsEventStreamResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}

// ForwardUpstreamResponseBody 逐块转发上游响应体，避免为图片 Base64 或 SSE 事件设置固定行长上限。
// 本函数负责取消绑定和关闭 resp.Body；SSE 必须使用有完成判据的 ForwardEventStream。
func ForwardUpstreamResponseBody(c *gin.Context, resp *http.Response, defaultContentType string, flush bool) error {
	if c == nil || c.Request == nil || resp == nil || resp.Body == nil {
		return errors.New("转发上游响应缺少请求或响应体")
	}

	defer codec.BindStreamBody(c.Request.Context(), resp.Body)()
	// 透传模式未在本地解压响应体，保留 Content-Encoding 等实体头供客户端自行解压
	upstreamreq.ForwardResponseHeadersEx(resp.Header, c.Writer, false)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = defaultContentType
	}
	if contentType != "" {
		c.Header("Content-Type", contentType)
	}

	if IsEventStreamResponse(resp) {
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		flush = true
	}

	c.Status(resp.StatusCode)
	var flusher http.Flusher
	if flush {
		flusher = c.Writer
	}
	bufPtr := utils.GetChunkBufferPtr32KB()
	defer utils.PutChunkBufferPtr32KB(bufPtr)
	buffer := bufPtr[:]
	markedFirstChunk := false

	for {
		if err := c.Request.Context().Err(); err != nil {
			return err
		}
		n, readErr := resp.Body.Read(buffer)
		if err := c.Request.Context().Err(); err != nil {
			return err
		}
		if n > 0 {
			if !markedFirstChunk {
				common.MarkRequestLogFirstToken(c)
				markedFirstChunk = true
			}
			if writeErr := common.WriteStream(c.Writer, flusher, buffer[:n]); writeErr != nil {
				return writeErr
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

// ForwardJSONWithUsage 解码透传接口的完整 JSON 响应；上游未报告用量时按原始请求估算。
func ForwardJSONWithUsage(c *gin.Context, resp *http.Response, env *config.EnvConfig, start time.Time, requestBody []byte, protocol string) (*types.Usage, error) {
	env = common.RequestLogEnv(c, env)
	defer resp.Body.Close()

	body, err := common.ReadProxyJSON(c, resp, env, start, protocol)
	if err != nil {
		return nil, err
	}

	usage := tokenusage.ExtractJSONUsage(body)
	if usage == nil {
		usage = &types.Usage{InputTokens: tokenusage.EstimateTokens(string(requestBody)), Estimated: true}
	}
	return usage, common.WriteUpstreamJSON(c, resp, resp.StatusCode, body)
}
