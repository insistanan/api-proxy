package gemini

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters/togemini"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func streamConvertedToGemini(c *gin.Context, resp *http.Response, protocol string) (*types.Usage, error) {
	converter, err := togemini.NewStream(protocol)
	if err != nil {
		return nil, err
	}
	reader := codec.NewSSEEventReader(c.Request.Context(), resp.Body)
	defer reader.Release()
	for !converter.Terminated() {
		if err := pipeline.AttachedStreamVetoError(common.ProxyContext(c)); err != nil {
			return converter.Usage(), err
		}
		if !reader.Scan() {
			break
		}
		event := reader.Event()
		if event.Data == "" {
			continue
		}
		chunks, err := converter.Feed([]byte(event.Data))
		if err != nil {
			return converter.Usage(), reader.DataError(fmt.Errorf("%w（Gemini 流式）: %w", codec.ErrResponseConversion, err))
		}
		for _, chunk := range chunks {
			if err := feedGeminiStreamChunk(c, &chunk); err != nil {
				return converter.Usage(), err
			}
			if err := writeGeminiSSE(c, chunk); err != nil {
				return converter.Usage(), err
			}
		}
	}
	if err := common.VerifyUpstreamSSE(c, converter.Completed(), reader.Err()); err != nil {
		return converter.Usage(), err
	}
	final, err := converter.Final()
	if err != nil {
		return converter.Usage(), fmt.Errorf("%w（Gemini 流式）: %w", codec.ErrResponseConversion, err)
	}
	if err := common.FlushStreamRestoration(c); err != nil {
		return converter.Usage(), err
	}
	return converter.Usage(), writeGeminiSSE(c, final)
}
