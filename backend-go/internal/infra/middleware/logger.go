package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"insistanan/api-proxy/internal/infra/config"
)

// 默认跳过日志的路径前缀（仅 GET 请求）。
// 这些端点由前端按秒级周期轮询，访问日志与鉴权成功日志只会淹没真实故障，
// 因此统一静默；/api/forest/ 与 /api/conversations 为前端定时刷新入口。
var defaultSkipPrefixes = []string{
	"/api/messages/channels",
	"/api/responses/channels",
	"/api/gemini/channels",
	"/api/messages/global/stats",
	"/api/responses/global/stats",
	"/api/gemini/global/stats",
	"/api/security/gate/pending",
	"/api/forest/",
}

// defaultSkipPaths 是只静默列表入口本身的路径：会话详情 GET 仍保留访问日志，
// 便于审计"看过哪个会话"，而列表每 3 秒刷新一次，静默后不影响定位。
var defaultSkipPaths = []string{"/api/conversations"}

// RoutePattern 只返回模板，避免把路径参数写入日志。
func RoutePattern(r *http.Request) string {
	if ctx := chi.RouteContext(r.Context()); ctx != nil {
		if pattern := ctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return "<unmatched>"
}

// ClientIP 仅接受可解析的转发地址，避免把任意请求头写入日志。
func ClientIP(r *http.Request) string {
	for _, name := range []string{"X-Forwarded-For", "X-Real-IP"} {
		raw, _, _ := strings.Cut(r.Header.Get(name), ",")
		if ip := net.ParseIP(strings.TrimSpace(raw)); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

// FilteredLogger 在请求结束时直接取已匹配的路由模板。
func FilteredLogger(env *config.EnvConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			response := Track(w)
			if !slog.Default().Enabled(r.Context(), slog.LevelInfo) || (env.QuietPollingLogs && isSilentRequest(r)) {
				next.ServeHTTP(response, r)
				return
			}
			started := time.Now()
			next.ServeHTTP(response, r)
			slog.Info("[HTTP-访问] 请求结束", "method", r.Method, "route", RoutePattern(r), "ip", ClientIP(r), "status", response.Status(), "duration_ms", time.Since(started).Milliseconds())
		})
	}
}

// Recovery 不记录 panic 值或请求正文，已交付的流不再叠加错误响应。
func Recovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := Track(w)
		defer func() {
			if cause := recover(); cause != nil {
				if cause == http.ErrAbortHandler {
					panic(cause)
				}
				if !response.Written() {
					response.WriteHeader(http.StatusInternalServerError)
				}
				slog.Error("[HTTP-恢复] 请求处理异常", "method", r.Method, "route", RoutePattern(r), "status", response.Status(), "ip", ClientIP(r), "stack", string(debug.Stack()))
			}
		}()
		next.ServeHTTP(response, r)
	})
}

// isSilentRequest 判断静默模式下是否跳过访问日志与鉴权成功日志；业务日志由各调用方控制。
// OPTIONS 预检与健康检查始终静默；GET 请求按 defaultSkipPrefixes 前缀和只匹配入口本身的 defaultSkipPaths 判定。
func isSilentRequest(r *http.Request) bool {
	if r.Method == http.MethodOptions || r.URL.Path == "/health" {
		return true
	}
	if r.Method != http.MethodGet {
		return false
	}

	path := r.URL.Path
	for _, prefix := range defaultSkipPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return slices.Contains(defaultSkipPaths, strings.TrimSuffix(path, "/"))
}
