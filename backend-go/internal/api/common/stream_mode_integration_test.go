package common_test

import (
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
	"insistanan/api-proxy/internal/api/chat"
	"insistanan/api-proxy/internal/api/gemini"
	"insistanan/api-proxy/internal/api/messages"
	"insistanan/api-proxy/internal/api/responses"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestChannelStreamMode_ClientDeliveryAcrossProtocols(t *testing.T) {
	fixtures := map[string]string{
		"claude":    `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"reason"},{"type":"text","text":"answer"},{"type":"tool_use","id":"call","name":"read","input":{"path":"file"}}],"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":10}}`,
		"openai":    `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"answer","reasoning_content":"reason","tool_calls":[{"id":"call","type":"function","function":{"name":"read","arguments":"{\"path\":\"file\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":10}}`,
		"responses": `{"id":"r","object":"response","status":"completed","model":"m","output":[{"id":"rs","type":"reasoning","summary":[{"type":"summary_text","text":"reason"}]},{"id":"msg","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"answer","annotations":[]}]},{"id":"fc","type":"function_call","call_id":"call","name":"read","arguments":"{\"path\":\"file\"}"}],"usage":{"input_tokens":20,"output_tokens":10}}`,
		"gemini":    `{"responseId":"g","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"reason","thought":true},{"text":"answer"},{"functionCall":{"id":"call","name":"read","args":{"path":"file"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":10}}`,
	}
	for _, entry := range []string{"messages", "responses", "chat", "gemini"} {
		for _, protocol := range []string{"claude", "openai", "responses", "gemini"} {
			if entry == "chat" && protocol != "openai" {
				continue
			}
			for _, mode := range []string{"stream", "non_stream"} {
				t.Run(entry+"/"+protocol+"/"+mode, func(t *testing.T) {
					upstreamStream := mode == "stream"
					requested := !upstreamStream
					outbound := make(chan bool, 1)
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						body, err := io.ReadAll(r.Body)
						if err != nil {
							http.Error(w, err.Error(), 500)
							return
						}
						stream := gjson.GetBytes(body, "stream").Bool()
						if protocol == "gemini" {
							stream = strings.Contains(r.URL.Path, ":streamGenerateContent") && r.URL.Query().Get("alt") == "sse"
						}
						outbound <- stream
						payload := []byte(fixtures[protocol])
						if stream {
							payload, err = converters.ResponseJSONToSSE(protocol, payload)
							if err != nil {
								http.Error(w, err.Error(), 500)
								return
							}
							w.Header().Set("Content-Type", "text/event-stream")
						} else {
							w.Header().Set("Content-Type", "application/json")
						}
						_, _ = w.Write(payload)
					}))
					t.Cleanup(upstream.Close)
					cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
					require.NoError(t, err)
					t.Cleanup(func() { _ = cfg.Close() })
					_, err = cfg.AddChannel(entry, config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "mode", BaseURL: upstream.URL, ServiceType: protocol, APIKeys: []string{"fixture-key"}, StreamMode: mode}})
					require.NoError(t, err)
					metric := metrics.NewMetricsManager()
					affinity := session.NewTraceAffinityManager()
					kind := scheduler.ChannelKind(entry)
					channelScheduler := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{kind: metric}, affinity, urlhealth.NewURLManager(time.Second, 3))
					t.Cleanup(channelScheduler.Stop)
					env := config.DefaultEnvConfig()
					env.ProxyAccessKey = "fixture-access"
					router := gin.New()
					var path, body string
					switch entry {
					case "messages":
						path = "/v1/messages"
						body = fmt.Sprintf(`{"model":"m","stream":%t,"max_tokens":100,"messages":[{"role":"user","content":"hello"}]}`, requested)
						router.POST(path, messages.Handler(env, cfg, channelScheduler))
					case "responses":
						path = "/v1/responses"
						body = fmt.Sprintf(`{"model":"m","stream":%t,"max_output_tokens":100,"input":"hello"}`, requested)
						manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "sessions.db"), time.Hour, 0, 0)
						require.NoError(t, err)
						t.Cleanup(manager.Stop)
						router.POST(path, responses.Handler(env, cfg, manager, channelScheduler))
					case "chat":
						path = "/v1/chat/completions"
						body = fmt.Sprintf(`{"model":"m","stream":%t,"messages":[{"role":"user","content":"hello"}]}`, requested)
						router.POST(path, chat.Handler(env, cfg, channelScheduler))
					case "gemini":
						action := "generateContent"
						if requested {
							action = "streamGenerateContent"
						}
						path = "/v1beta/models/m:" + action
						body = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"maxOutputTokens":100}}`
						router.POST("/v1beta/models/*modelAction", gemini.Handler(env, cfg, channelScheduler))
					}
					req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
					req.Header.Set("Authorization", "Bearer fixture-access")
					req.Header.Set("Content-Type", "application/json")
					recorder := httptest.NewRecorder()
					router.ServeHTTP(recorder, req)
					require.Equal(t, 200, recorder.Code, recorder.Body.String())
					select {
					case actual := <-outbound:
						require.Equal(t, upstreamStream, actual)
					default:
						t.Fatal("没有发送上游请求")
					}
					require.Contains(t, recorder.Body.String(), "answer")
					require.Contains(t, recorder.Body.String(), "reason")
					require.Contains(t, recorder.Body.String(), "read")
					require.Contains(t, recorder.Body.String(), "file")
					if requested {
						require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
						require.True(t, recorder.Flushed)
					} else {
						require.True(t, gjson.Valid(recorder.Body.String()), recorder.Body.String())
						require.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
					}
				})
			}
		}
	}
}
