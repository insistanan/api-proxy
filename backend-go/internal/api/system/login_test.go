package system

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
)

func TestLoginSetup_RequiresOldKeyAndLocksAfterCommit(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PROXY_ACCESS_KEY", "old-proxy-key")
	t.Setenv("PROXY_LOGIN_KEY", "")
	t.Setenv("ENABLE_WEB_UI", "true")
	env, err := config.LoadEnvConfig()
	require.NoError(t, err)
	r := gin.New()
	r.Use(middleware.WebAuthMiddleware(env, nil))
	RegisterLoginRoutes(r, env)
	r.GET("/api/private", middleware.AdminAuthMiddleware(env), func(c *gin.Context) { c.Status(204) })
	request := func(method, path, body, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, w.Body.String())
		return w
	}
	status := request("GET", "/api/auth/status", "", "", 200)
	require.JSONEq(t, `{"setupRequired":true,"accessKeyRequired":false,"loginKeyRequired":true}`, status.Body.String())
	require.Equal(t, "no-store", status.Header().Get("Cache-Control"))
	request("GET", "/api/private", "", "old-proxy-key", 401)
	request("POST", "/api/auth/setup", `{"accessKey":"wrong","loginKey":"new-console-password"}`, "", 401)
	require.NoFileExists(t, ".env")
	request("POST", "/api/auth/setup", `{"accessKey":"old-proxy-key","loginKey":"short"}`, "", 400)
	request("POST", "/api/auth/setup", `{"accessKey":"old-proxy-key","loginKey":"new-console-password"}`, "", 200)
	values, err := godotenv.Read(".env")
	require.NoError(t, err)
	require.Equal(t, "new-console-password", values["PROXY_LOGIN_KEY"])
	request("GET", "/api/private", "", "old-proxy-key", 401)
	request("GET", "/api/private", "", "new-console-password", 204)
	request("POST", "/api/auth/setup", `{"accessKey":"old-proxy-key","loginKey":"another-console-password"}`, "", 409)
	status = request("GET", "/api/auth/status", "", "", 200)
	require.JSONEq(t, `{"setupRequired":false,"accessKeyRequired":false,"loginKeyRequired":false}`, status.Body.String())
	// 模拟新进程重新加载 .env。
	require.NoError(t, os.Unsetenv("PROXY_LOGIN_KEY"))
	_, err = config.LoadDotEnv()
	require.NoError(t, err)
	reloaded, err := config.LoadEnvConfig()
	require.NoError(t, err)
	require.Equal(t, "new-console-password", reloaded.LoginKey())
}

func TestLoginSetup_DisabledWithWebUI(t *testing.T) {
	env := &config.EnvConfig{EnableWebUI: false}
	r := gin.New()
	r.Use(middleware.WebAuthMiddleware(env, nil))
	RegisterLoginRoutes(r, env)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		path := "/api/auth/status"
		if method == http.MethodPost {
			path = "/api/auth/setup"
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		require.Equal(t, 404, w.Code)
	}
}

func TestLoginSetup_FreshCredentialsImmediatelyAuthenticate(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PROXY_ACCESS_KEY", "")
	t.Setenv("PROXY_LOGIN_KEY", "")
	t.Setenv("ENABLE_WEB_UI", "true")
	require.NoError(t, os.WriteFile(".env", []byte(config.DefaultDotEnvContent), 0o600))
	env, err := config.LoadEnvConfig()
	require.NoError(t, err)
	r := gin.New()
	RegisterLoginRoutes(r, env)
	r.GET("/api/private", middleware.AdminAuthMiddleware(env), func(c *gin.Context) { c.Status(204) })
	r.GET("/v1/models", middleware.ProxyAuthMiddleware(env), func(c *gin.Context) { c.Status(204) })
	request := func(method, path, body, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, w.Body.String())
		return w
	}
	status := request("GET", "/api/auth/status", "", "", 200)
	require.JSONEq(t, `{"setupRequired":true,"accessKeyRequired":true,"loginKeyRequired":true}`, status.Body.String())
	for _, key := range []string{"", "new-proxy-key", "new-console-password"} {
		request("GET", "/v1/models", "", key, 401)
		request("GET", "/api/private", "", key, 401)
	}
	request("POST", "/api/auth/setup", `{"accessKey":"","loginKey":"new-console-password"}`, "", 400)
	request("POST", "/api/auth/setup", `{"accessKey":"new-proxy-key","loginKey":"new-console-password"}`, "", 200)
	request("GET", "/v1/models", "", "new-proxy-key", 204)
	request("GET", "/v1/models", "", "new-console-password", 401)
	request("GET", "/api/private", "", "new-console-password", 204)
	request("GET", "/api/private", "", "new-proxy-key", 401)
	request("POST", "/api/auth/setup", `{"accessKey":"another-proxy-key","loginKey":"another-console-password"}`, "", 409)
	require.NoError(t, os.Unsetenv("PROXY_ACCESS_KEY"))
	require.NoError(t, os.Unsetenv("PROXY_LOGIN_KEY"))
	_, err = config.LoadDotEnv()
	require.NoError(t, err)
	reloaded, err := config.LoadEnvConfig()
	require.NoError(t, err)
	require.Equal(t, "new-proxy-key", reloaded.AccessKey())
	require.Equal(t, "new-console-password", reloaded.LoginKey())
}
