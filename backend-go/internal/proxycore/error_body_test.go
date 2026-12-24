package proxycore

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestProxyErrorBody_PreservesProtocolEnvelope(t *testing.T) {
	cases := []struct {
		kind   scheduler.ChannelKind
		status int
		code   string
		want   string
	}{
		{
			scheduler.ChannelKindMessages, http.StatusBadRequest, "INVALID_REQUEST_BODY",
			`{"type":"error","error":{"type":"invalid_request_error","code":"INVALID_REQUEST_BODY","message":"消息"}}`,
		},
		{
			scheduler.ChannelKindChat, http.StatusTooManyRequests, "RATE_LIMITED",
			`{"error":{"type":"rate_limit_error","code":"RATE_LIMITED","message":"消息"}}`,
		},
		{
			scheduler.ChannelKindResponses, http.StatusInternalServerError, "",
			`{"error":{"type":"server_error","message":"消息"}}`,
		},
		{
			scheduler.ChannelKindGemini, http.StatusBadRequest, "MODEL_REQUIRED",
			`{"error":{"code":400,"message":"消息","status":"INVALID_ARGUMENT"}}`,
		},
	}
	for _, tc := range cases {
		body, err := json.Marshal(ProxyErrorBody(tc.kind, tc.status, tc.code, "消息"))
		require.NoError(t, err)
		require.JSONEq(t, tc.want, string(body), "协议 %s 的错误信封", tc.kind)
	}
}

func TestProxyContext_WriteErrorUsesRequestKind(t *testing.T) {
	recorder := httptest.NewRecorder()
	response := &proxyTestResponse{w: recorder, status: http.StatusOK}
	core := NewProxyContext(httptest.NewRequest(http.MethodPost, "/v1/messages", nil), response)
	core.State.Kind = scheduler.ChannelKindMessages
	core.WriteError(http.StatusConflict, "CONVERSATION_ROUTE_OVERRIDE", "固定渠道冲突")
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.JSONEq(t, `{"type":"error","error":{"type":"invalid_request_error","code":"CONVERSATION_ROUTE_OVERRIDE","message":"固定渠道冲突"}}`, recorder.Body.String())
}
