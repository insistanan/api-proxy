package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestAuth_ConsoleAndProxyKeysAreIndependent(t *testing.T) {
	for _, loginKey := range []string{"", "console-secret"} {
		t.Run("login="+loginKey, func(t *testing.T) {
			env := &config.EnvConfig{ProxyAccessKey: "proxy-secret", ProxyLoginKey: loginKey, EnableWebUI: true}
			r := gin.New()
			r.GET("/api/data", AdminAuthMiddleware(env), func(c *gin.Context) { c.Status(204) })
			r.GET("/v1/models", ProxyAuthMiddleware(env), func(c *gin.Context) { c.Status(204) })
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
				}
			}
		})
	}
}
