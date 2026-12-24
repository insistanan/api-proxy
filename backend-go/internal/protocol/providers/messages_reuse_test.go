package providers

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestMessagesRequest_ChannelOverrideDropsStaleEnvelope(t *testing.T) {
	body := []byte(`{"model":"demo","max_tokens":2048,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hello"}]}`)
	var parsed types.ClaudeRequest
	require.NoError(t, json.Unmarshal(body, &parsed))
	input := RequestInput{Ctx: t.Context(), Body: body, ClaudeRequest: &parsed}
	up := &config.UpstreamConfig{}
	up.ServiceType, up.BaseURL = "responses", "https://example.test"
	for _, effort := range []string{"auto", "inherit"} {
		up.ReasoningEffort = effort
		p := &MessagesResponsesProvider{}
		out, err := p.BuildRequest(input, up, "fixture")
		require.NoError(t, err)
		require.NoError(t, out.Request.Body.Close())
		if effort == "auto" {
			require.Nil(t, p.claudeReq.Thinking)
		} else {
			require.Same(t, &parsed, p.claudeReq)
		}
		require.NotNil(t, parsed.Thinking)
	}
}

func TestMessagesRequest_ReuseMatchesFreshCandidates(t *testing.T) {
	body := []byte(`{"model":"demo","max_tokens":2048,"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":[{"type":"text","text":"hi"}]},{"role":"user","content":"next"}],"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}]}`)
	var parsed types.ClaudeRequest
	require.NoError(t, json.Unmarshal(body, &parsed))
	before, err := json.Marshal(parsed)
	require.NoError(t, err)
	for _, service := range []string{"openai", "gemini", "responses"} {
		t.Run(service, func(t *testing.T) {
			up := &config.UpstreamConfig{}
			up.ServiceType, up.BaseURL = service, "https://example.test"
			build := func(request *types.ClaudeRequest) []byte {
				input := RequestInput{Ctx: t.Context(), Body: body, ClaudeRequest: request}
				out, err := GetProvider(service).BuildRequest(input, up, "fixture")
				require.NoError(t, err)
				return assertRequestBodyReplay(t, out.Request)
			}
			require.JSONEq(t, string(build(nil)), string(build(&parsed)))
			after, err := json.Marshal(parsed)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func BenchmarkMessagesRequestCandidates(b *testing.B) {
	for _, size := range []int{10 << 10, 100 << 10} {
		body := []byte(`{"model":"demo","max_tokens":2048,"messages":[{"role":"user","content":"` + strings.Repeat("x", size) + `"}]}`)
		for _, service := range []string{"openai", "gemini", "responses"} {
			b.Run(fmt.Sprintf("%s/%dKiB", service, size>>10), func(b *testing.B) {
				up := &config.UpstreamConfig{}
				up.ServiceType, up.BaseURL = service, "https://example.test"
				b.ReportAllocs()
				for b.Loop() {
					var parsed types.ClaudeRequest
					if err := json.Unmarshal(body, &parsed); err != nil {
						b.Fatal(err)
					}
					input := RequestInput{Ctx: b.Context(), Body: body, ClaudeRequest: &parsed}
					for range 2 {
						out, err := GetProvider(service).BuildRequest(input, up, "fixture")
						if err != nil {
							b.Fatal(err)
						}
						if err := out.Request.Body.Close(); err != nil {
							b.Fatal(err)
						}
					}
				}
			})
		}
	}
}

func BenchmarkAssistantOutputFingerprint(b *testing.B) {
	message := types.ClaudeMessage{Role: "assistant", Content: []any{
		map[string]any{"type": "text", "text": strings.Repeat("x", 10<<10)},
		map[string]any{"type": "tool_use", "id": "call_1", "name": "lookup", "input": map[string]any{"q": "example"}},
	}}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := claudeAssistantOutputFingerprint(message); err != nil {
			b.Fatal(err)
		}
	}
}

func TestAssistantFingerprint_CompatibleWithWire(t *testing.T) {
	for _, tc := range []struct{ message, wire string }{
		{`"hello"`, `[{"role":"assistant","content":[{"type":"output_text","text":"hello"}]}]`},
		{`[{"type":"text","text":"hello"},{"type":"thinking","thinking":"x"},{"type":"text","text":"!"}]`, `[{"role":"assistant","content":"hello!"}]`},
		{`[{"type":"tool_use","id":"c","name":"f","input":null}]`, `[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"}]`},
		{`[{"type":"thinking","thinking":"x"},{"type":"tool_use","id":"c","name":"f","input":{"a":1,"b":2}},{"type":"text","text":"ok"}]`, `[{"role":"assistant","content":"ok"},{"type":"function_call","call_id":"c","name":"f","arguments":"{\"b\":2,\"a\":1}"}]`},
		{`[{"type":"thinking","thinking":"x"}]`, `[]`},
	} {
		var items []types.ResponsesItem
		var msg types.ClaudeMessage
		require.NoError(t, json.Unmarshal([]byte(tc.wire), &items))
		require.NoError(t, json.Unmarshal([]byte(tc.message), &msg.Content))
		want, err := responsesAssistantOutputFingerprint(items)
		require.NoError(t, err)
		got, err := claudeAssistantOutputFingerprint(msg)
		require.NoError(t, err)
		require.Equal(t, want, got, tc.message)
	}
}
