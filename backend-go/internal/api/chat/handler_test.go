package chat

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestChatHostedWebSearchDoesNotBecomeClientFunction(t *testing.T) {
	for _, toolType := range []string{"web_search", "web_search_preview", "function"} {
		t.Run(toolType, func(t *testing.T) {
			body, err := json.Marshal(map[string]interface{}{
				"model": "test-model", "messages": []map[string]interface{}{{"role": "user", "content": "搜索"}},
				"tools":       []map[string]interface{}{{"type": toolType, "name": "web_search"}},
				"tool_choice": map[string]interface{}{"type": toolType, "name": "web_search"},
			})
			require.NoError(t, err)
			_, err = applyChatModelMapping(body, &config.UpstreamConfig{})
			if toolType == "function" {
				require.NoError(t, err, "客户端声明的普通同名函数应保留: %v", err)
			} else if !types.IsUnsupportedProtocol(err) {
				t.Fatalf("内置搜索应明确为候选协议不支持: %v", err)
			}
		})
	}
}

func TestApplyChatModelMapping_RejectsAsymmetricCustomTool(t *testing.T) {
	_, err := applyChatModelMapping([]byte(`{"model":"m","messages":[{"role":"developer","content":"hi"}],"tools":[{"type":"custom","name":"run"}]}`), &config.UpstreamConfig{})
	if _, ok := err.(*types.UnsupportedProtocolError); !ok {
		t.Fatalf("应明确拒绝单向工具适配: %v", err)
	}
}

func TestApplyChatModelMapping_RejectsForcedToolWithoutDeclaration(t *testing.T) {
	for _, choice := range []string{`"required"`, `{"type":"function","name":"lookup"}`} {
		_, err := applyChatModelMapping([]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"tool_choice":`+choice+`}`), &config.UpstreamConfig{})
		if _, ok := err.(*types.InvalidRequestError); !ok {
			t.Fatalf("未声明工具的强制约束应为请求错误: %v", err)
		}
	}
}

func TestApplyChatModelMapping_NormalizesReasoningEffort(t *testing.T) {
	input := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"ultra"}`)
	out, err := applyChatModelMapping(input, &config.UpstreamConfig{})
	require.NoError(t, err, "applyChatModelMapping 不应报错: %v", err)

	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(out, &payload), "解析结果失败")
	if got := payload["reasoning_effort"]; got != "max" {
		t.Fatalf("reasoning_effort = %#v, 期望 max", got)
	}
}

func TestApplyChatModelMapping_RejectsInvalidReasoningEffort(t *testing.T) {
	input := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"future"}`)
	if _, err := applyChatModelMapping(input, &config.UpstreamConfig{}); err == nil {
		t.Fatal("非法 reasoning_effort 应返回错误")
	}
}

func TestApplyChatModelMapping_RejectsInvalidModalities(t *testing.T) {
	_, err := applyChatModelMapping([]byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"modalities":{"text":true}}`), &config.UpstreamConfig{})
	require.Error(t, err, "不能将非法 modalities 静默修改")
}

func TestHandleSuccess_ReadFailureUsesDecodeEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	readErr := errors.New("upstream body closed")
	_, err := handleSuccess(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(failingBody{readErr}),
	}, &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, time.Now(), false, []byte(`{"model":"m"}`))
	require.True(t, errors.Is(err, readErr), "应保留读取错误: %v", err)
	require.False(t, recorder.Code != http.StatusBadGateway, "状态码 = %d, 期望 502", recorder.Code)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	require.False(t, payload["error"] != "Failed to decode upstream response", "错误信封 = %#v", payload)
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
