package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// newTestContext 构造只带方法与路径的 Gin 上下文，用于验证静默判定。
func newTestContext(t *testing.T, method, path string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(method, path, nil)
	return c
}

func TestIsSilentRequest_DefaultPollingEndpoints(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		want   bool
	}{
		{"闸门待确认列表", http.MethodGet, "/api/security/gate/pending", true},
		{"闸门待确认列表带查询参数", http.MethodGet, "/api/security/gate/pending?limit=10", true},
		{"森林世界", http.MethodGet, "/api/forest/world", true},
		{"森林计时器", http.MethodGet, "/api/forest/timer", true},
		{"健康检查", http.MethodGet, "/health", true},
		{"预检", http.MethodOptions, "/api/security/gate/pending", true},
		{"会话列表入口", http.MethodGet, "/api/conversations", true},
		{"会话列表入口尾部斜杠", http.MethodGet, "/api/conversations/", true},
		{"会话详情保留日志", http.MethodGet, "/api/conversations/conv_1", false},
		{"命令决定保留日志", http.MethodPost, "/api/security/gate/pending/1/decision", false},
		{"森林访问保留日志", http.MethodPost, "/api/forest/visit", false},
		{"渠道列表不在此名单", http.MethodGet, "/api/settings/gateway", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestContext(t, tt.method, tt.path)
			if got := isDefaultSilentRequest(c, defaultSkipPrefixes); got != tt.want {
				t.Fatalf("isDefaultSilentRequest(%s %s) = %v，期望 %v", tt.method, tt.path, got, tt.want)
			}
		})
	}
}

// Auth-Success 复用同一判定：轮询端点必须静默，详情与写操作仍记录。
func TestIsPollingEndpoint_MatchesSilentList(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		want   bool
	}{
		{"闸门待确认列表", http.MethodGet, "/api/security/gate/pending", true},
		{"森林世界", http.MethodGet, "/api/forest/world", true},
		{"会话列表入口", http.MethodGet, "/api/conversations", true},
		{"会话详情", http.MethodGet, "/api/conversations/conv_1", false},
		{"上游渠道列表", http.MethodGet, "/api/responses/channels", true},
		{"普通管理接口", http.MethodGet, "/api/settings", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestContext(t, tt.method, tt.path)
			if got := isPollingEndpoint(c); got != tt.want {
				t.Fatalf("isPollingEndpoint(%s %s) = %v，期望 %v", tt.method, tt.path, got, tt.want)
			}
		})
	}
}
