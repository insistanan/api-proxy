package messages_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/api/gemini"
	"insistanan/api-proxy/internal/api/messages"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func TestEmptyBody_RejectBeforeObservation(t *testing.T) {
	env := &config.EnvConfig{ProxyAccessKey: "test-access", MaxRequestBodySize: 1024}
	router := common.NewRouter()
	router.Post("/v1/messages", messages.Handler(env, nil, nil, pipeline.NewPipeline()))
	router.Post("/v1beta/models/*", gemini.Handler(env, nil, nil, pipeline.NewPipeline()))
	for _, tc := range []struct{ path, field, value string }{
		{"/v1/messages", "error.code", "INVALID_REQUEST_BODY"},
		{"/v1beta/models/demo:generateContent", "error.status", "INVALID_ARGUMENT"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, http.NoBody)
		req.Header.Set("x-api-key", env.ProxyAccessKey)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Equal(t, tc.value, gjson.GetBytes(w.Body.Bytes(), tc.field).String())
		require.Contains(t, gjson.GetBytes(w.Body.Bytes(), "error.message").String(), "请求体不能为空")
	}
}
