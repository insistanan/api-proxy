package messages

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
)

func TestBufferedStreamDeliversQueuedTextBeforeUpstreamError(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	env := &config.EnvConfig{}
	ctx := NewStreamContext(context.Background(), env)
	events := make(chan string, 3)
	events <- "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\n"
	events <- "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"
	events <- "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"queued text\"}}\n\n"
	close(events)
	upstreamErr := errors.New("upstream disconnected")
	// 错误在开始消费前已到达，确定覆盖先收到错误的顺序。
	_, err := processStreamEvents(c, c.Writer, c.Writer, &upstreamMessageEvents{data: events, pendingErr: upstreamErr}, ctx, env, time.Now(), nil)
	require.ErrorIs(t, err, upstreamErr)
	output := recorder.Body.String()
	require.Contains(t, output, "queued text")
	require.Less(t, strings.Index(output, "queued text"), strings.Index(output, "event: error"))
	require.Less(t, strings.Index(output, "event: content_block_stop"), strings.Index(output, "event: error"))
	require.NotContains(t, output, "event: message_stop")
}

func TestStreamSynthesisPreservesLineBudget(t *testing.T) {
	event := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"visible\"}}\nid: trailing metadata\n\n"
	dataEnd := strings.Index(event, "\nid:") - 1 // 容量按行计算，不计换行符。
	for _, limit := range []int{dataEnd - 1, dataEnd, len(event)} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
		env := &config.EnvConfig{}
		ctx := NewStreamContext(context.Background(), env)
		ctx.LoggingEnabled, ctx.SeenMessageStart = true, true
		ctx.Synthesizer = codec.NewStreamSynthesizer("claude", limit)
		previous := codec.NewStreamSynthesizer("claude", limit)
		for line := range strings.SplitSeq(event, "\n") {
			previous.ProcessLine(line)
		}
		require.NoError(t, ProcessStreamEvent(c, c.Writer, c.Writer, event, ctx, env, nil))
		require.Equal(t, previous.GetSynthesizedContent(), ctx.Synthesizer.GetSynthesizedContent(), "limit=%d", limit)
		require.Equal(t, previous.Truncated(), ctx.Synthesizer.Truncated(), "limit=%d", limit)
	}
}
