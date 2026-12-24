package providers

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestChatStreamFinishReasons(t *testing.T) {
	for _, tc := range []struct{ finish, stop string }{
		{"stop", "end_turn"}, {"length", "max_tokens"}, {"content_filter", "refusal"}, {"unknown", ""},
	} {
		t.Run(tc.finish, func(t *testing.T) {
			body := `data: {"choices":[{"delta":{"content":"partial"},"finish_reason":"` + tc.finish + `"}]}` + "\n\ndata: [DONE]\n\n"
			events, failures := collectChatToolStream(t, body)
			if tc.stop == "" {
				require.Len(t, failures, 1)
				require.ErrorIs(t, failures[0], codec.ErrResponseConversion)
				require.NotErrorIs(t, failures[0], codec.ErrInvalidEvent)
				require.NotContains(t, events, "event: message_stop")
			} else {
				require.Empty(t, failures)
				require.Contains(t, events, `"stop_reason":"`+tc.stop+`"`)
			}
		})
	}
}

func TestChatResponseToolsRequireIdentity(t *testing.T) {
	for _, call := range []string{
		`{"function":{"name":"read","arguments":"{}"}}`,
		`{"id":"c","function":{"arguments":"{}"}}`,
		`{"id":" ","function":{"name":"read","arguments":"{}"}}`,
		`{"id":"c","function":{"name":" ","arguments":"{}"}}`,
	} {
		_, err := (&OpenAIProvider{}).ConvertToClaudeResponse(&types.ProviderResponse{Body: []byte(
			`{"choices":[{"message":{"tool_calls":[` + call + `]},"finish_reason":"tool_calls"}]}`,
		)})
		require.Error(t, err, call)
	}
}

func TestChatStreamTools_InvalidIndexNeverExecutes(t *testing.T) {
	for _, index := range []string{`-1`, `0.5`, `"0"`, `null`} {
		body := `data: {"choices":[{"delta":{"tool_calls":[{"index":` + index + `,"id":"c","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
		events, failures := collectChatToolStream(t, body)
		require.Len(t, failures, 1, index)
		require.ErrorIs(t, failures[0], codec.ErrInvalidEvent, index)
		require.NotContains(t, events, `"type":"tool_use"`, index)
	}
}

func TestChatStreamTools_ContentXMLIsIndependentOfToolCall(t *testing.T) {
	// 合成数据复现上游先返回结构化调用、再在正文中返回 XML 残片的顺序。
	text := "<parameter name=\"timeout\">900000</parameter>\n</function>\n</tool_call>"
	encoded, err := json.Marshal(text)
	require.NoError(t, err)
	body := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"shell","arguments":"{\"command\":\"pwd\"}"}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"content":` + string(encoded) + `}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
	events, failures := collectChatToolStream(t, body)
	require.Empty(t, failures)
	var visible strings.Builder
	for _, line := range strings.Split(events, "\n") {
		if strings.HasPrefix(line, "data: ") {
			payload := gjson.Parse(strings.TrimPrefix(line, "data: "))
			if payload.Get("delta.type").String() == "text_delta" {
				visible.WriteString(payload.Get("delta.text").String())
			}
		}
	}
	require.Equal(t, text, visible.String(), "正文中的 XML 不能被猜成另一次工具调用或静默删除")
	require.Equal(t, 1, strings.Count(events, `"type":"tool_use"`))
	require.Contains(t, events, `"stop_reason":"tool_use"`)
}

func TestChatStreamTools_InvalidCallsNeverComplete(t *testing.T) {
	for _, tc := range []struct {
		name, id, toolName, arguments string
	}{
		{"broken_json", "c", "read", "{"},
		{"empty_arguments", "c", "read", ""},
		{"array", "c", "read", "[]"},
		{"null", "c", "read", "null"},
		{"scalar", "c", "read", "42"},
		{"trailing_json", "c", "read", "{}{}"},
		{"missing_id", "", "read", "{}"},
		{"blank_id", " ", "read", "{}"},
		{"missing_name", "c", "", "{}"},
		{"blank_name", "c", " ", "{}"},
	} {
		for _, terminal := range []string{"finish_reason", "done"} {
			t.Run(tc.name+"/"+terminal, func(t *testing.T) {
				calls := []any{
					map[string]any{"index": 0, "id": "valid", "function": map[string]any{"name": "read", "arguments": "{}"}},
					map[string]any{"index": 1, "id": tc.id, "function": map[string]any{"name": tc.toolName, "arguments": tc.arguments}},
				}
				chunk, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": calls}}}})
				require.NoError(t, err)
				body := "data: " + string(chunk) + "\n\n"
				if terminal == "finish_reason" {
					body += "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"
				}
				body += "data: [DONE]\n\n"
				events, failures := collectChatToolStream(t, body)
				require.Len(t, failures, 1)
				require.ErrorIs(t, failures[0], codec.ErrInvalidEvent)
				require.NotContains(t, events, `"type":"tool_use"`, "同批任一调用无效时不能交付其它工具")
				require.NotContains(t, events, "event: message_stop")
				require.NotContains(t, events, "event: message_delta")
			})
		}
	}
}

func TestChatStreamTools_FragmentedNamesAndParallelCalls(t *testing.T) {
	state := newChatToClaudeStreamState()
	state.capture = &chatReasoningCapture{}
	first := state.ProcessLine(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"re","arguments":"{"}},{"index":1,"id":"b","function":{"name":"se","arguments":""}}]}}]}`)
	require.NotContains(t, strings.Join(first, ""), `"type":"tool_use"`)
	second := state.ProcessLine(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"name":"arch","arguments":"{}"}},{"index":0,"function":{"name":"ad","arguments":"\"n\":9007199254740993}"}}]}}]}`)
	require.Empty(t, second, "工具身份和参数定稿前不能交付工具事件")
	final := state.ProcessLine(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
	require.False(t, state.Failed(), state.streamError)
	var names, ids, arguments []string
	for _, event := range final {
		for _, line := range strings.Split(event, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			payload := gjson.Parse(strings.TrimPrefix(line, "data: "))
			if payload.Get("content_block.type").String() == "tool_use" {
				names = append(names, payload.Get("content_block.name").String())
				ids = append(ids, payload.Get("content_block.id").String())
			}
			if payload.Get("delta.type").String() == "input_json_delta" {
				arguments = append(arguments, payload.Get("delta.partial_json").String())
			}
		}
	}
	require.Equal(t, []string{"read", "search"}, names)
	require.Equal(t, []string{"a", "b"}, ids)
	require.Equal(t, []string{`{"n":9007199254740993}`, `{}`}, arguments)
	require.Equal(t, "read", state.capture.toolCalls[0].Function.Name)
	require.Contains(t, strings.Join(state.ProcessLine("data: [DONE]"), ""), "event: message_stop")
}

func TestChatStream_HiddenReasoningCapturedByProvider(t *testing.T) {
	cache := NewReasoningCache()
	t.Cleanup(func() { require.NoError(t, cache.Close()) })
	provider := &OpenAIProvider{reasoningCache: cache, reasoningScope: "scope", hideReasoning: true}
	wire := `data: {"choices":[{"delta":{"reasoning_content":"hidden","content":"hello"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	events, failures, err := provider.HandleStreamResponseCtx(t.Context(), io.NopCloser(strings.NewReader(wire)))
	require.NoError(t, err)
	var output strings.Builder
	for event := range events {
		output.WriteString(event)
	}
	for failure := range failures {
		require.NoError(t, failure)
	}
	require.NotContains(t, output.String(), "hidden")
	require.Contains(t, output.String(), "hello")
	message := types.OpenAIMessage{Role: "assistant", Content: "hello"}
	require.Equal(t, "hidden", cache.LookupAssistantMessage(message, "scope"))
	require.Empty(t, cache.LookupAssistantMessage(message, "other"))
}

func TestChatStream_CaptureOverflowKeepsDeliveryAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name, delta, finish, expected string
		failed                        bool
	}{
		{"正文", `{"content":"ok"}`, "stop", `"stop_reason":"end_turn"`, false},
		{"正常工具", `{"tool_calls":[{"id":"a","function":{"name":"read","arguments":"{}"}}]}`, "stop", `"stop_reason":"tool_use"`, false},
		{"无效参数", `{"tool_calls":[{"id":"a","function":{"name":"read","arguments":"{"}}]}`, "tool_calls", "", true},
		{"只有思考", `{"content":"  "}`, "stop", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newChatToClaudeStreamState()
			state.hideReasoning = true
			state.capture = &chatReasoningCapture{bytes: MaxReasoningCacheEntryBytes - 1}
			state.ProcessLine(`data: {"choices":[{"delta":{"reasoning_content":"thinking"}}]}`)
			require.Nil(t, state.capture)
			state.ProcessLine(`data: {"choices":[{"delta":` + tc.delta + `,"finish_reason":"` + tc.finish + `"}]}`)
			events := strings.Join(state.ProcessLine("data: [DONE]"), "")
			require.Equal(t, tc.failed, state.Failed(), state.streamError)
			if tc.failed {
				require.NotContains(t, events, "message_stop")
			} else {
				require.Contains(t, events, tc.expected)
			}
			require.Nil(t, state.capture)
		})
	}
}

func TestChatStreamTools_DoneAndEOFValidateBeforeDelivery(t *testing.T) {
	for _, terminal := range []string{"data: [DONE]\n\n", "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"} {
		body := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n" + terminal
		events, failures := collectChatToolStream(t, body)
		require.Empty(t, failures)
		require.Equal(t, 1, strings.Count(events, `"type":"tool_use"`))
		require.Contains(t, events, `"stop_reason":"tool_use"`)
		require.Contains(t, events, "event: message_stop")
	}
}

func TestChatStreamTools_ArgumentsBeforeIdentity(t *testing.T) {
	state := newChatToClaudeStreamState()
	state.ProcessLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]}}]}`)
	state.ProcessLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"read","arguments":"\"a.go\"}"}}]}}]}`)
	final := strings.Join(state.ProcessLine("data: [DONE]"), "")
	require.False(t, state.Failed(), state.streamError)
	require.Contains(t, final, `"id":"c","name":"read"`)
	require.Contains(t, final, `"partial_json":"{\"path\":\"a.go\"}"`)
	require.Contains(t, final, `"stop_reason":"tool_use"`)
}

func TestChatStreamTools_UnfinishedStreamNeverDeliversTools(t *testing.T) {
	for _, tail := range []string{"", "data: {\"error\":{\"message\":\"failed\"}}\n\n"} {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"Reading.\",\"tool_calls\":[{\"index\":0,\"id\":\"c\",\"function\":{\"name\":\"read\",\"arguments\":\"{}\"}}]}}]}\n\n" + tail
		events, failures := collectChatToolStream(t, body)
		require.Len(t, failures, 1)
		require.Contains(t, events, `"text":"Reading."`)
		require.NotContains(t, events, `"type":"tool_use"`)
		require.NotContains(t, events, "event: message_stop")
	}
}

func collectChatToolStream(t *testing.T, body string) (string, []error) {
	t.Helper()
	events, errors, err := (&OpenAIProvider{}).HandleStreamResponseCtx(context.Background(), io.NopCloser(strings.NewReader(body)))
	require.NoError(t, err)
	var output strings.Builder
	for event := range events {
		output.WriteString(event)
	}
	var failures []error
	for failure := range errors {
		failures = append(failures, failure)
	}
	return output.String(), failures
}
