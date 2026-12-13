package messages

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMessagesStripsEmptySignaturesBeforeForwarding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	router, _, capture := newContentSafetyTestRouter(t)

	payload := `{
		"model": "` + contentSafetyTestModel + `",
		"max_tokens": 32,
		"messages": [
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "step 1", "signature": ""},
					{"type": "thinking", "thinking": "step 2", "signature": null},
					{"type": "thinking", "thinking": "step 3", "signature": "sig-valid-123"},
					{"type": "text", "text": "done"}
				]
			},
			{"role": "user", "content": "continue"}
		]
	}`

	resp := performContentSafetyMessagesRequest(t, router, payload, "req-strip-empty-signatures")
	require.Equal(t, http.StatusOK, resp.Code, "响应 = %s", resp.Body.String())

	upstreamBody := capture.lastBody(t)
	blocks := gjson.GetBytes(upstreamBody, "messages.0.content").Array()
	require.Len(t, blocks, 4)
	require.False(t, blocks[0].Get("signature").Exists(), "空字符串 signature 应已移除: %s", blocks[0].Raw)
	require.False(t, blocks[1].Get("signature").Exists(), "null signature 应已移除: %s", blocks[1].Raw)
	require.Equal(t, "sig-valid-123", blocks[2].Get("signature").String(), "有效 signature 应保留")
}
