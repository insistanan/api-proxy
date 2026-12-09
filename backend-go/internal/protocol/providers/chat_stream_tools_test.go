package providers

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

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
				require.NotContains(t, events, `"type":"tool_use"`, "同批任一调用无效时不能交付其它工具")
				require.NotContains(t, events, "event: message_stop")
				require.NotContains(t, events, "event: message_delta")
			})
		}
	}
}

func TestChatStreamTools_FragmentedNamesAndParallelCalls(t *testing.T) {
	state := newChatToClaudeStreamState()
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
	require.Equal(t, "read", state.assistantToolCalls[0].Function.Name)
	require.Contains(t, strings.Join(state.ProcessLine("data: [DONE]"), ""), "event: message_stop")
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
