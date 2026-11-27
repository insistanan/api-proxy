package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// 用内存发送出口覆盖真实 handler，验证继承开关、协议转换与最终身份一致，不访问官方服务。
func TestConvertedRequestIdentityFollowsUpstream(t *testing.T) {
	previousMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(previousMode) })
	for _, entry := range []string{"messages", "responses"} {
		for _, mode := range []struct {
			name, identity, wantIdentity string
			targetEnabled                bool
		}{
			{"inherit-on", "inherit", "", true},
			{"inherit-off", "inherit", "", false},
			{"api", "api", "", true},
			{"compatibility-forced", "compatibility", "", false},
			// 显式身份无视全局开关，并可跨协议注入。
			{"claude-code-forced", "claude-code", "claude", false},
			{"codex-forced", "codex", "codex", false},
		} {
			t.Run(entry+"/"+mode.name, func(t *testing.T) {
				r, app := newChannelAdminTestRouter(t)
				require.NoError(t, app.cfgManager.SetFuzzyModeEnabled(false))
				target, upstream, sourceUA := "messages", "claude", "codex_cli_rs/fixture"
				body := `{"model":"fixture","input":"hello","max_output_tokens":128}`
				if entry == "messages" {
					target, upstream, sourceUA = "responses", "responses", "claude-cli/2.1.0"
					body = `{"model":"fixture","max_tokens":128,"messages":[{"role":"user","content":"hello"}]}`
				}
				// 继承/兼容模式按上游协议选择默认身份；显式身份直接生效。
				defaultIdentity := "codex"
				if entry == "responses" {
					defaultIdentity = "claude"
				}
				wantIdentity := mode.wantIdentity
				if wantIdentity == "" {
					if mode.identity == "compatibility" || (mode.identity == "inherit" && mode.targetEnabled) {
						wantIdentity = defaultIdentity
					}
				}
				require.NoError(t, app.cfgManager.SetClientDisguiseEnabled(target, mode.targetEnabled))
				require.NoError(t, app.cfgManager.SetClientDisguiseEnabled(entry, !mode.targetEnabled))
				channelAdminRequest(t, r, http.MethodPost, "/api/"+entry+"/channels", fmt.Sprintf(
					`{"name":"official","baseUrl":"https://upstream.example/v1/%s","useFullUrl":true,"apiKeys":["fixture-key"],"serviceType":%q,"clientIdentityMode":%q}`,
					target, upstream, mode.identity), http.StatusOK)
				app.envCfg = &config.EnvConfig{ProxyAccessKey: "test-admin", LogLevel: "error", MaxRequestBodySize: 1024 * 1024, RequestTimeout: 5502, ResponseHeaderTimeout: 5}
				app.contentSafetyPipeline = pipeline.NewContentSafetyPipeline(app.cfgManager)
				db, err := sqlitedb.Open(filepath.Join(t.TempDir(), "conversations.db"))
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, db.Close()) })
				registry, err := conversation.NewPersistentRegistryWithDB(db)
				require.NoError(t, err)
				t.Cleanup(func() { registry.Stop() })
				app.conversationRegistry = registry
				app.channelScheduler.SetConversationRegistry(registry)
				manager, err := session.NewPersistentSessionManagerWithDB(db, time.Hour, 0, 0)
				require.NoError(t, err)
				t.Cleanup(func() { manager.Stop() })
				app.sessionManager = manager
				app.setupProxyEndpoints(r)
				client, err := httpclient.GetManager().GetClient(httpclient.ClientOptions{Timeout: 5502 * time.Millisecond, ResponseHeaderTimeout: 5 * time.Second})
				require.NoError(t, err)
				original := client.Transport
				t.Cleanup(func() { client.Transport = original })
				calls := 0
				client.Transport = freePoolTransport(func(req *http.Request) (*http.Response, error) {
					calls++
					require.Equal(t, "/v1/"+target, req.URL.Path)
					data, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.Equal(t, int64(len(data)), req.ContentLength)
					require.NotNil(t, req.GetBody)
					replay, err := req.GetBody()
					require.NoError(t, err)
					replayed, err := io.ReadAll(replay)
					require.NoError(t, err)
					require.NoError(t, replay.Close())
					require.True(t, bytes.Equal(data, replayed))
					require.Empty(t, req.Header.Get("Chatgpt-Account-Id"))
					if target == "messages" {
						// codex 身份跨协议注入 claude 上游时会写入 Originator / session_id。
						if wantIdentity != "codex" {
							require.Empty(t, req.Header.Get("Originator"))
							require.Empty(t, req.Header.Get("Session_id"))
						}
						require.Equal(t, "2023-06-01", req.Header.Get("Anthropic-Version"))
						require.True(t, gjson.GetBytes(data, "messages").IsArray())
						// 体伪装只对 Messages 格式正文生效，Codex 身份无体伪装。
						require.Equal(t, wantIdentity == "claude", gjson.GetBytes(data, "metadata.user_id").Exists())
					} else {
						require.True(t, gjson.GetBytes(data, "input").IsArray())
						// Responses 体 + claude 身份仅注入头，体伪装跳过。
						require.False(t, gjson.GetBytes(data, "metadata.user_id").Exists())
					}
					switch wantIdentity {
					case "claude":
						require.True(t, strings.HasPrefix(req.Header.Get("User-Agent"), "claude-cli/"))
						require.Contains(t, req.Header.Get("Anthropic-Beta"), "claude-code-")
						if target == "messages" {
							require.Contains(t, string(data), "x-anthropic-billing-header:")
						}
					case "codex":
						require.True(t, strings.HasPrefix(req.Header.Get("User-Agent"), "codex_cli_rs/"))
						require.NotEmpty(t, req.Header.Get("Originator"))
						require.NotEmpty(t, req.Header.Get("Session_id"))
						require.Empty(t, req.Header.Get("X-Claude-Code-Session-Id"))
					default:
						require.Equal(t, "api-proxy", req.Header.Get("User-Agent"))
						require.Empty(t, req.Header.Get("X-App"))
						if target == "messages" {
							// 不伪装时仅保留协议级 anthropic-* 头，客户端传入值原样透传。
							require.Equal(t, "source-beta", req.Header.Get("Anthropic-Beta"))
						} else {
							require.Empty(t, req.Header.Get("Anthropic-Beta"))
						}
					}
					return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"context_length_exceeded","message":"fixture end"}}`)), Request: req}, nil
				})
				req := httptest.NewRequest(http.MethodPost, "/v1/"+entry, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Api-Key", "test-admin")
				req.Header.Set("User-Agent", sourceUA)
				req.Header.Set("Originator", "codex_cli_rs")
				req.Header.Set("Session_id", "source-session")
				req.Header.Set("Anthropic-Beta", "source-beta")
				req.Header.Set("X-App", "cli")
				req.Header.Set("Chatgpt-Account-Id", "source-account")
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				require.Equal(t, 1, calls, w.Body.String())
			})
		}
	}
}
