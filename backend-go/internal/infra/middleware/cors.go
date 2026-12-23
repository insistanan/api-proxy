package middleware

import (
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// CORSMiddleware CORS 中间件
func CORSMiddleware(envCfg *config.EnvConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			current := envCfg.Current()
			// 如果未启用 CORS，直接跳过
			if !current.EnableCORS {
				next.ServeHTTP(w, r)
				return
			}

			origin := r.Header.Get("Origin")

			// 开发环境允许所有 localhost 源
			if envCfg.IsDevelopment() {
				if origin != "" && strings.Contains(origin, "localhost") {
					w.Header().Set("Access-Control-Allow-Origin", origin)
				}
			} else {
				// 生产环境使用配置的源
				w.Header().Set("Access-Control-Allow-Origin", current.CORSOrigin)
			}

			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, x-api-key, x-goog-api-key, anthropic-version, X-API-Proxy-Type, X-Proxy-Purpose, X-Proxy-Test-Effort, X-Channel-ID")
			w.Header().Set("Access-Control-Expose-Headers", "X-Api-Proxy-Compaction, X-Admin-Auth-Verified")
			// 仅在非 * 时设置 credentials，避免浏览器拒绝 credentials + * 组合
			if current.CORSOrigin != "*" {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}

			// 处理预检请求
			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
