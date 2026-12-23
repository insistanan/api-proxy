package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestAuth_ConsoleAndProxyKeysAreIndependent(t *testing.T) {
	for _, loginKey := range []string{"", "console-secret"} {
		t.Run("login="+loginKey, func(t *testing.T) {
			env := &config.EnvConfig{ProxyAccessKey: "proxy-secret", ProxyLoginKey: loginKey, EnableWebUI: true}
			r := chi.NewRouter()
			r.With(AdminAuthMiddleware(env)).Get("/api/data", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
			r.With(ProxyAuthMiddleware(env)).Get("/v1/models", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
			for _, route := range []string{"/api/data", "/v1/models"} {
				for _, key := range []string{"", "wrong", "proxy-secret", "console-secret"} {
					req := httptest.NewRequest(http.MethodGet, route, nil)
					req.Header.Set("x-api-key", key)
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					want := 401
					if route == "/api/data" && loginKey != "" && key == loginKey || route == "/v1/models" && key == "proxy-secret" {
						want = 204
					}
					require.Equal(t, want, w.Code, "%s key=%s", route, key)
					if route == "/api/data" && want == http.StatusNoContent {
						require.Equal(t, "true", w.Header().Get("X-Admin-Auth-Verified"))
					} else {
						require.Empty(t, w.Header().Get("X-Admin-Auth-Verified"))
					}
				}
			}
		})
	}
}

func TestAdminAuth_AuthenticatedBusinessUnauthorizedPreservesVerification(t *testing.T) {
	env := config.DefaultEnvConfig()
	env.ProxyLoginKey = "console-secret"
	r := chi.NewRouter()
	r.Use(CORSMiddleware(env))
	r.With(AdminAuthMiddleware(env)).Get("/api/console/test", func(w http.ResponseWriter, r *http.Request) {
		Track(w).JSON(http.StatusUnauthorized, map[string]any{"error": "upstream key rejected"})
	})
	for _, key := range []string{"", "wrong", "console-secret"} {
		req := httptest.NewRequest(http.MethodGet, "/api/console/test", nil)
		req.Header.Set("x-api-key", key)
		req.Header.Set("Origin", "http://localhost:5173")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Contains(t, w.Header().Get("Access-Control-Expose-Headers"), "X-Admin-Auth-Verified")
		if key == "console-secret" {
			require.Equal(t, "true", w.Header().Get("X-Admin-Auth-Verified"))
			require.JSONEq(t, `{"error":"upstream key rejected"}`, w.Body.String())
		} else {
			require.Empty(t, w.Header().Get("X-Admin-Auth-Verified"))
		}
	}
}
