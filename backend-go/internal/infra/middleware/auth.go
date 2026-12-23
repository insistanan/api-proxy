package middleware

import (
	"log/slog"
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// AdminAuthMiddleware 仅接受管理密码，空值保持锁定。
func AdminAuthMiddleware(env *config.EnvConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := getAPIKey(r)
			if key == "" || key != env.LoginKey() {
				slog.Warn("[鉴权-管理] 验证失败", "method", r.Method, "route", RoutePattern(r), "ip", ClientIP(r), "status", 401, "missing", key == "")
				Track(w).JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized", "message": "Invalid or missing access key"})
				return
			}
			// 上游也可能返回 401，控制台据此保留已验证的登录态。
			w.Header().Set("X-Admin-Auth-Verified", "true")
			if !env.QuietPollingLogs || !isSilentRequest(r) {
				slog.Info("[鉴权-管理] 验证成功", "method", r.Method, "route", RoutePattern(r), "ip", ClientIP(r))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// getAPIKey 获取 API 密钥
func getAPIKey(r *http.Request) string {
	// 从 header 获取
	if key := r.Header.Get("x-api-key"); key != "" {
		return key
	}

	if auth := r.Header.Get("Authorization"); auth != "" {
		// 移除 Bearer 前缀
		return strings.TrimPrefix(auth, "Bearer ")
	}

	// 支持 Gemini SDK 的 x-goog-api-key 头部
	if key := r.Header.Get("x-goog-api-key"); key != "" {
		return key
	}

	return ""
}

// AuthorizeProxy 在进入编排或本地计量前校验代理密钥。
func AuthorizeProxy(w http.ResponseWriter, r *http.Request, env *config.EnvConfig) bool {
	key := getAPIKey(r)
	if key != "" && key == env.AccessKey() {
		return true
	}
	slog.Warn("[鉴权-代理] 验证失败", "method", r.Method, "route", RoutePattern(r), "ip", ClientIP(r), "status", 401, "missing", key == "")
	Track(w).JSON(http.StatusUnauthorized, map[string]string{"error": "Invalid proxy access key"})
	return false
}

func ProxyAuthMiddleware(env *config.EnvConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if AuthorizeProxy(w, r, env) {
				next.ServeHTTP(w, r)
			}
		})
	}
}
