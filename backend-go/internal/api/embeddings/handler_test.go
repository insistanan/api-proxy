package embeddings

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
)

func decodePayload(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &payload))
	return payload
}

// 渠道设置了输出维度时，覆盖客户端请求里的 dimensions，其他字段原样保留。
func TestRewriteEmbeddingsPayloadOverridesDimensions(t *testing.T) {
	up := &config.UpstreamConfig{ServiceType: "openai", EmbeddingsDimensions: 1024}
	body := []byte(`{"model":"text-embedding-3-small","input":["你好，世界"],"dimensions":1536}`)

	out, err := rewriteEmbeddingsPayload(body, up)
	require.NoError(t, err)
	payload := decodePayload(t, out)
	require.Equal(t, float64(1024), payload["dimensions"])
	require.Equal(t, []interface{}{"你好，世界"}, payload["input"])
	require.Equal(t, "text-embedding-3-small", payload["model"])
}

// 客户端未传 dimensions 且渠道设置了维度时，补上渠道维度。
func TestRewriteEmbeddingsPayloadAddsDimensionsWhenMissing(t *testing.T) {
	up := &config.UpstreamConfig{ServiceType: "openai", EmbeddingsDimensions: 1024}
	body := []byte(`{"model":"text-embedding-3-small","input":"hi"}`)

	out, err := rewriteEmbeddingsPayload(body, up)
	require.NoError(t, err)
	require.Equal(t, float64(1024), decodePayload(t, out)["dimensions"])
}

func TestHandleSuccess_ReadFailureUsesDecodeEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
	readErr := errors.New("upstream body closed")
	_, err := handleSuccess(c, &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(failingBody{readErr}),
	}, &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, time.Now(), []byte(`{"model":"m","input":"hi"}`))
	require.ErrorIs(t, err, readErr)
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"error":"Failed to decode upstream response"`)
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
