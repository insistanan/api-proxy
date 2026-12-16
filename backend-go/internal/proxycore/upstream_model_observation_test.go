package proxycore

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestSentUpstreamModel_OnlyFinalRequest(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"/v1beta/models/example:generateContent?key=fixture", "example"},
		{"/v1beta/models/example:streamGenerateContent?alt=sse", "example"},
		{"/v1beta/tunedModels/custom:generateContent", "tunedModels/custom"},
		{"/v1beta/models/example:countTokens", ""},
		{"/custom?model=example", ""},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		require.Equal(t, tc.want, sentUpstreamModel(req, "gemini"))
	}
	const payload = `{"input":[{"model":"tool"}],"model":"outbound"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	require.Empty(t, sentUpstreamModel(req, "responses"))
	body, err := upstreamreq.ReadBufferedBody(req)
	require.NoError(t, err)
	require.Equal(t, payload, string(body))
	require.Equal(t, "outbound", sentUpstreamModel(req, "responses"))
	remaining, ok := upstreamreq.BufferedBytes(req)
	require.True(t, ok)
	require.Equal(t, payload, string(remaining))
}

func TestResponseModel_OmitEchoedKey(t *testing.T) {
	ctx, observer := codec.WithResponseModelObserver(t.Context(), "openai", false)
	codec.ObserveUpstreamJSON(ctx, []byte(`{"model":"example/fixture-key"}`))
	observation := availabilityObservation{apiKey: "fixture-key", sentModel: "example", responseModel: observer}
	sent, reported, conflict := observation.modelsForLog()
	require.Equal(t, "example", sent)
	require.Empty(t, reported)
	require.False(t, conflict)
}

func TestResponseModel_RetryDoesNotInheritFailedAttempt(t *testing.T) {
	store := setupLifecycleLogStore(t)
	logs := metrics.NewRequestLogStore(store)
	c := newAttemptTestContext(t.Context())
	a := UpstreamAttempt{
		Context:    c,
		Kind:       scheduler.ChannelKindMessages,
		APIType:    "Messages",
		LogContext: AttemptLogContext{Model: "alias", RequestLogStore: logs},
	}
	start := time.Now()
	for _, service := range []string{"gemini", "openai"} {
		a.Upstream = &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: service, Name: service}}
		a.beginAvailabilityObservation(a.Upstream, "fixture")
		a.observeResponseModel(&http.Response{Request: c.Request})
		if service == "gemini" {
			codec.ObserveUpstreamJSON(c.Request.Context(), []byte(`{"modelVersion":"first-response"}`))
			a.finish("", "fixture", "req-retry", start, attemptResult{status: attemptFailed, retried: true})
		} else {
			codec.ObserveUpstreamJSON(c.Request.Context(), []byte(`{"choices":[]}`))
			a.finish("", "fixture", "req-retry", start, attemptResult{status: attemptCompleted})
		}
	}
	require.NoError(t, store.Flush())
	entries, total, err := logs.ListPage(t.Context(), logger.RequestLogPageOptions{RequestID: "req-retry", Order: "asc"})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, entries, 2)
	require.NotEqual(t, entries[0].AttemptID, entries[1].AttemptID)
	require.Equal(t, "first-response", entries[0].UpstreamResponseModel)
	require.Empty(t, entries[1].UpstreamResponseModel)
	require.False(t, entries[1].UpstreamResponseModelConflict)
	stats, err := store.QueryRequestStats(t.Context(), logger.RequestStatsFilter{
		From: start.UnixMilli(), To: time.Now().UnixMilli(), Search: "FIRST-RESPONSE",
	}, time.Minute, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), stats.Summary.TotalRequests)
	require.Equal(t, []string{"alias"}, stats.Facets.Models)
}
