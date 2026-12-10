package providers

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
)

func TestConversionMatrix_ResponsesModelMapping(t *testing.T) {
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "responses.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	for _, target := range []string{"claude", "openai", "gemini", "responses"} {
		for _, scenario := range []struct{ name, fields string }{
			{"text", ""},
			{"hosted_search", `,"tools":[{"type":"web_search"}]`},
			{"dynamic_tools", `,"tools":[{"type":"web_search"},{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}],"tool_choice":"auto"`},
		} {
			t.Run(target+"/"+scenario.name, func(t *testing.T) {
				upstream := matrixUpstream(target)
				body := []byte(`{"model":"client-alias","input":"hello"` + scenario.fields + `}`)
				outcome, err := (&ResponsesProvider{SessionManager: manager}).BuildRequest(RequestInput{
					Ctx: context.Background(), Body: body, ConversationID: t.Name(),
				}, upstream, "key")
				require.NoError(t, err)
				assertMatrixModel(t, target, assertRequestBodyReplay(t, outcome.Request), outcome.Request)
			})
		}
	}
}

func TestConversionMatrix_MessagesModelAndTools(t *testing.T) {
	for _, target := range []string{"claude", "openai", "gemini", "responses"} {
		for _, body := range []string{
			`{"model":"client-alias","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`,
			`{"model":"client-alias","max_tokens":4096,"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{}}}],"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"lookup","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"result"}]}]}`,
		} {
			t.Run(target, func(t *testing.T) {
				outcome, err := GetProvider(target).BuildRequest(RequestInput{
					Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages", Body: []byte(body),
				}, matrixUpstream(target), "key")
				require.NoError(t, err)
				assertMatrixModel(t, target, assertRequestBodyReplay(t, outcome.Request), outcome.Request)
			})
		}
	}
}

func TestConversionMatrix_ChatBudgetField(t *testing.T) {
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "responses.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	for _, model := range []string{"gpt-5", "o3", "gpt-4o", "kimi-k2"} {
		for _, entry := range []string{"responses", "messages"} {
			t.Run(model+"/"+entry, func(t *testing.T) {
				upstream := matrixUpstream("openai")
				upstream.ModelMapping["client-alias"] = []string{model}
				input := RequestInput{Ctx: context.Background(), ConversationID: t.Name()}
				var outcome *RequestOutcome
				var err error
				if entry == "responses" {
					input.Body = []byte(`{"model":"client-alias","max_output_tokens":4096,"input":"hello"}`)
					outcome, err = (&ResponsesProvider{SessionManager: manager}).BuildRequest(input, upstream, "key")
				} else {
					input.Body = []byte(`{"model":"client-alias","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`)
					outcome, err = GetProvider("openai").BuildRequest(input, upstream, "key")
				}
				require.NoError(t, err)
				body := assertRequestBodyReplay(t, outcome.Request)
				field, absent := "max_completion_tokens", "max_tokens"
				if model == "gpt-4o" {
					field, absent = absent, field
				}
				require.Equal(t, int64(4096), gjson.GetBytes(body, field).Int())
				require.False(t, gjson.GetBytes(body, absent).Exists())
			})
		}
	}
}

func TestConversionMatrix_ChatBudgetOverride(t *testing.T) {
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "responses.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		for _, entry := range []string{"responses", "messages"} {
			t.Run(field+"/"+entry, func(t *testing.T) {
				upstream := matrixUpstream("openai")
				model := "gpt-5"
				if field == "max_completion_tokens" {
					model = "gpt-4o"
				}
				upstream.ModelMapping["client-alias"] = []string{model}
				upstream.ExtraParams = map[string]string{field: "8192"}
				input := RequestInput{Ctx: context.Background(), ConversationID: t.Name()}
				var outcome *RequestOutcome
				var err error
				if entry == "responses" {
					input.Body = []byte(`{"model":"client-alias","max_output_tokens":4096,"input":"hello"}`)
					outcome, err = (&ResponsesProvider{SessionManager: manager}).BuildRequest(input, upstream, "key")
				} else {
					input.Body = []byte(`{"model":"client-alias","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`)
					outcome, err = GetProvider("openai").BuildRequest(input, upstream, "key")
				}
				require.NoError(t, err)
				body := assertRequestBodyReplay(t, outcome.Request)
				require.Equal(t, int64(8192), gjson.GetBytes(body, field).Int())
				other := "max_tokens"
				if field == other {
					other = "max_completion_tokens"
				}
				require.False(t, gjson.GetBytes(body, other).Exists(), "渠道覆盖不能残留另一预算字段")
			})
		}
	}
}

func matrixUpstream(target string) *config.UpstreamConfig {
	return &config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{ServiceType: target, BaseURL: "https://example.test"},
		UpstreamModelRouting: config.UpstreamModelRouting{
			ModelMapping: map[string][]string{"client-alias": {"mapped-model"}},
		},
		UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: true},
	}
}

func assertMatrixModel(t *testing.T, target string, body []byte, request *http.Request) {
	t.Helper()
	if target == "gemini" {
		require.Contains(t, request.URL.Path, "/models/mapped-model:")
	} else {
		require.Equal(t, "mapped-model", gjson.GetBytes(body, "model").String())
	}
}
