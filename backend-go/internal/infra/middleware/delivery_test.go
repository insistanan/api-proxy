package middleware

import (
	"bytes"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestRecovery_RespectsDeliveryAndLogsOnlyTemplate(t *testing.T) {
	old, output, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() { slog.SetDefault(old); log.SetOutput(output); log.SetFlags(flags) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	router := chi.NewRouter()
	router.Use(FilteredLogger(config.DefaultEnvConfig()), Recovery)
	router.Route("/api", func(api chi.Router) {
		api.Get("/sample/{id}", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Has("stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, err := w.Write([]byte("data: ok\n\n"))
				require.NoError(t, err)
			} else {
				Track(w).SetStatus(202)
			}
			panic("private-panic-value")
		})
	})
	for _, tc := range []struct {
		query string
		code  int
		body  string
	}{
		{"?q=private-query", 500, ""}, {"?stream=private-query", 200, "data: ok\n\n"},
	} {
		logs.Reset()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/sample/private-id"+tc.query, nil)
		req.Header.Set("Authorization", "Bearer private-credential")
		router.ServeHTTP(rec, req)
		require.Equal(t, tc.code, rec.Code)
		require.Equal(t, tc.body, rec.Body.String())
		require.Contains(t, logs.String(), `"route":"/api/sample/{id}"`)
		require.Contains(t, logs.String(), `"duration_ms":`)
		require.NotContains(t, logs.String(), "private-")
	}
}
