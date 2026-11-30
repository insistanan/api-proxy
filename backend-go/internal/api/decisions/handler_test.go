package decisions

import (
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

func TestHandleSuccess_ReadFailureUsesDecodeEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/decisions", nil)
	readErr := errors.New("upstream body closed")
	_, err := handleSuccess(c, &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(failingBody{readErr}),
	}, &config.EnvConfig{MaxRequestBodySize: 1024 * 1024}, time.Now(), []byte(`{"model":"m"}`))
	require.ErrorIs(t, err, readErr)
	require.Equal(t, http.StatusBadGateway, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"error":"Failed to decode upstream response"`)
}

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
