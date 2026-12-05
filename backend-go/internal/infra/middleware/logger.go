package middleware

import (
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
)

// 默认跳过日志的路径前缀（仅 GET 请求）。
// 这些端点由前端按秒级周期轮询，访问日志与 Auth-Success 只会淹没真实故障，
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

// ReleaseRequestData 必须放在最外层，等其他中间件收尾后再释放请求数据。
// Gin 入池时不会清空 Request 和 Keys，不能让空闲 Context 继续持有正文和会话快照。
func ReleaseRequestData() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			c.Request = nil
			c.Keys = nil
		}()
		c.Next()
	}
}

// FilteredLogger 根据 QuietPollingLogs 选择访问日志的输出方式。
// 开启时，指定前缀的 GET 请求、健康检查和 OPTIONS 预检不输出访问日志，
// 其余请求记录开始、结束、状态码和耗时；日志只记录路由模板，避免路径参数泄露凭据。
// 这个开关只影响访问日志，各业务组件的日志仍由调用方控制。
func FilteredLogger(envCfg *config.EnvConfig, skipPrefixes ...string) gin.HandlerFunc {
	if len(skipPrefixes) == 0 {
		skipPrefixes = defaultSkipPrefixes
	}

	return func(c *gin.Context) {
		if envCfg.QuietPollingLogs && isDefaultSilentRequest(c, skipPrefixes) {
			c.Next()
			return
		}

		start := time.Now()
		log.Printf("┌──────── %s %s", c.Request.Method, requestRoute(c))
		c.Next()
		log.Printf("└──────── %s %s · 状态 %d · 耗时 %s",
			c.Request.Method, requestRoute(c), c.Writer.Status(), time.Since(start).Round(time.Millisecond))
	}
}

func requestRoute(c *gin.Context) string {
	if route := c.FullPath(); route != "" {
		return route
	}
	return "<unmatched>"
}

// isSilentRequest 判断静默模式下是否跳过访问日志；业务日志由各调用方控制。
func isSilentRequest(c *gin.Context, skipPrefixes []string) bool {
	// 静默模式下跳过 OPTIONS 预检与健康检查的访问日志。
	if c.Request.Method == http.MethodOptions || c.Request.URL.Path == "/health" {
		return true
	}

	if c.Request.Method != http.MethodGet {
		return false
	}

	path := c.Request.URL.Path
	for _, prefix := range skipPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// isDefaultSilentRequest 在默认静默名单上判断：前缀列表之外，
// 还额外静默只匹配入口本身的 defaultSkipPaths。
func isDefaultSilentRequest(c *gin.Context, skipPrefixes []string) bool {
	if isSilentRequest(c, skipPrefixes) {
		return true
	}
	if c.Request.Method != http.MethodGet {
		return false
	}
	return slices.Contains(defaultSkipPaths, strings.TrimSuffix(c.Request.URL.Path, "/"))
}
