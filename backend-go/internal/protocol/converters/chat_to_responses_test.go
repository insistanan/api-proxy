package converters

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestConvertResponsesToOpenAIChatRequest(t *testing.T) {
	for _, tc := range []struct {
		name, input, model string
		stream             bool
		want               map[string]string
	}{
		{"文本与指令", `{"model":"gpt-4","input":"Hello, world!","instructions":"Be helpful."}`, "gpt-4o", false,
			map[string]string{"messages": `[{"role":"system","content":"Be helpful."},{"role":"user","content":"Hello, world!"}]`}},
		{"消息数组与工具", `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Weather?"}]}],"tools":[{"name":"get_weather","description":"Weather","parameters":{"type":"object","properties":{"location":{"type":"string"}}}}]}`, "gpt-4o", true,
			map[string]string{"messages": `[{"role":"user","content":"Weather?"}]`, "tools": `[{"type":"function","function":{"name":"get_weather","description":"Weather","parameters":{"type":"object","properties":{"location":{"type":"string"}}}}}]`}},
		{"custom 工具", `{"input":"Run","tools":[{"type":"custom","name":"code_exec","format":{"type":"text"}}],"tool_choice":{"type":"custom","name":"code_exec"}}`, "gpt-4o", false,
			map[string]string{"tools.0.type": `"function"`, "tools.0.function.name": `"code_exec"`, "tools.0.function.parameters.properties.input.type": `"string"`, "tool_choice": `{"type":"function","function":{"name":"code_exec"}}`}},
		{"工具调用与结果", `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Weather?"}]},{"type":"function_call","call_id":"c","name":"weather","arguments":"{\"location\":\"NYC\"}"},{"type":"function_call_output","call_id":"c","output":"Sunny"}]}`, "gpt-4o", false,
			map[string]string{"messages.#": `3`, "messages.1.role": `"assistant"`, "messages.1.tool_calls.0.id": `"c"`, "messages.1.tool_calls.0.function.name": `"weather"`, "messages.2": `{"role":"tool","tool_call_id":"c","content":"Sunny"}`}},
		{"推理强度", `{"input":"Think","reasoning":{"effort":"high"}}`, "o1-mini", false,
			map[string]string{"reasoning_effort": `"high"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := convertResponsesRequestToOpenAIChat(tc.model, []byte(tc.input), tc.stream, nil, nil, nil)
			require.NoError(t, err)
			require.True(t, gjson.ValidBytes(got))
			require.Equal(t, tc.model, gjson.GetBytes(got, "model").String())
			require.Equal(t, tc.stream, gjson.GetBytes(got, "stream").Bool())
			for path, want := range tc.want {
				require.JSONEq(t, want, gjson.GetBytes(got, path).Raw, path)
			}
		})
	}
}

func TestConvertOpenAIChatToResponses_Stream(t *testing.T) {
	// 模拟 OpenAI Chat Completions SSE 流
	sseLines := []string{
		`data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":" world!"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-123","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`data: [DONE]`,
	}

	originalReq := []byte(`{"model":"gpt-4o","input":"Hi"}`)

	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)

	require.NotEmpty(t, allEvents, "should produce events")
	for _, name := range []string{"response.created", "response.in_progress", "response.completed", "response.output_text.delta"} {
		require.NotEmpty(t, matchingEvents(allEvents, name), "缺少事件 %s", name)
	}
}

// Gemini 风格 usageMetadata（thinking 模型）：candidatesTokenCount 不含
// thoughtsTokenCount，output_tokens 必须合并两者；thoughts 同时作为显式
// reasoning 明细，优先于本地字符估算（与 parseGeminiUsage 同口径）。
func TestConvertOpenAIChatToResponses_GeminiThoughtsMergedIntoOutput(t *testing.T) {
	ctx := context.Background()
	originalReq := []byte(`{"model":"gpt-4o","input":"Hi"}`)

	// 流式：早期 chunk 只报 prompt+thoughts（无 candidates），尾 chunk 报 candidates。
	sseLines := []string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}],"usage":{"promptTokenCount":1000,"cachedContentTokenCount":900,"thoughtsTokenCount":7}}`,
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"promptTokenCount":1000,"cachedContentTokenCount":900,"candidatesTokenCount":20,"thoughtsTokenCount":7}}`,
		`data: [DONE]`,
	}
	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)
	var completed gjson.Result
	for _, ev := range allEvents {
		if strings.Contains(ev, "response.completed") {
			completed = gjson.Parse(extractSSEPayload(ev))
		}
	}
	require.True(t, completed.Exists(), "应产生 response.completed 事件")
	usage := completed.Get("response.usage")
	require.Equal(t, int64(100), usage.Get("input_tokens").Int(), "input 应为 prompt(1000)-cached(900)")
	require.Equal(t, int64(27), usage.Get("output_tokens").Int(), "output 应为 candidates(20)+thoughts(7)")
	require.Equal(t, int64(7), usage.Get("output_tokens_details.reasoning_tokens").Int(), "thoughts 应作为显式 reasoning 明细")

	// 非流式：同一合并口径。
	nonStream := `{"id":"c2","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"promptTokenCount":1000,"cachedContentTokenCount":900,"candidatesTokenCount":20,"thoughtsTokenCount":7}}`
	result, convertErr := ConvertOpenAIChatToResponsesNonStream(ctx, "gpt-4o", originalReq, nil, []byte(nonStream))
	require.NoError(t, convertErr)
	nonUsage := gjson.Get(result, "usage")
	require.Equal(t, int64(27), nonUsage.Get("output_tokens").Int())
	require.Equal(t, int64(7), nonUsage.Get("output_tokens_details.reasoning_tokens").Int())
}

func TestConvertOpenAIChatToResponses_ToolCall(t *testing.T) {
	// 模拟带 tool_call 的 SSE 流
	sseLines := []string{
		`data: {"id":"chatcmpl-456","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-456","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"loc"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-456","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"ation\": \"NYC\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-456","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}

	originalReq := []byte(`{"model":"gpt-4o","input":"What's the weather?","tools":[{"name":"get_weather"}]}`)

	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)

	for _, name := range []string{"response.output_item.added", "response.function_call_arguments.delta", "response.function_call_arguments.done"} {
		require.NotEmpty(t, matchingEvents(allEvents, name), "缺少工具事件 %s", name)
	}
	for _, event := range matchingEvents(allEvents, "response.output_item.added", "function_call") {
		require.Equal(t, "get_weather", gjson.Get(extractSSEPayload(event), "item.name").String())
	}
	require.NotEmpty(t, matchingEvents(allEvents, "response.output_item.added", "function_call"))
}

func TestConvertOpenAIChatToResponses_ParallelToolCalls(t *testing.T) {
	// 两个并行 tool call，首 chunk 各携带 id+name
	sseLines := []string{
		`data: {"id":"chatcmpl-para","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"id":"call_a1","type":"function","function":{"name":"get_weather","arguments":""}},{"index":1,"id":"call_a2","type":"function","function":{"name":"get_time","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-para","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":\"NYC\"}"}},{"index":1,"function":{"arguments":"{\"tz\":\"EST\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-para","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}

	originalReq := []byte(`{"model":"gpt-4o","input":"Weather and time?","tools":[{"name":"get_weather"},{"name":"get_time"}]}`)

	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)

	// 收集所有 output_item.added 事件的 name
	addedNames := make(map[int]string)
	doneCount := 0
	for _, ev := range allEvents {
		if strings.Contains(ev, "response.output_item.added") {
			payload := extractSSEPayload(ev)
			root := gjson.Parse(payload)
			oi := int(root.Get("output_index").Int())
			addedNames[oi] = root.Get("item.name").String()
		}
		if strings.Contains(ev, "response.output_item.done") {
			doneCount++
		}
	}

	require.Equal(t, map[int]string{0: "get_weather", 1: "get_time"}, addedNames)
	require.Equal(t, 2, doneCount)
}

func TestConvertOpenAIChatToResponses_ReasoningTextToolCallMixedOutputIndex(t *testing.T) {
	// reasoning → text → tool_call 的混合输出，验证 output_index 连续递增
	sseLines := []string{
		// reasoning content
		`data: {"id":"chatcmpl-mix","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Let me think..."},"finish_reason":null}]}`,
		// text content
		`data: {"id":"chatcmpl-mix","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"content":"I'll check the weather."},"finish_reason":null}]}`,
		// tool call
		`data: {"id":"chatcmpl-mix","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_mix1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"NYC\"}"}}]},"finish_reason":null}]}`,
		// finish
		`data: {"id":"chatcmpl-mix","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	}

	originalReq := []byte(`{"model":"o1","input":"Weather in NYC?","tools":[{"name":"get_weather"}]}`)

	allEvents := collectChatResponses("o1", originalReq, sseLines)

	for _, tc := range []struct {
		needles []string
		index   int64
	}{
		{[]string{"response.reasoning_summary_part.added"}, 0},
		{[]string{"response.output_text.delta"}, 1},
		{[]string{"response.output_item.added", "function_call"}, 2},
		{[]string{"response.function_call_arguments.done"}, 2},
	} {
		events := matchingEvents(allEvents, tc.needles...)
		require.NotEmpty(t, events, "缺少事件 %v", tc.needles)
		for _, event := range events {
			require.Equal(t, tc.index, gjson.Get(extractSSEPayload(event), "output_index").Int(), "%v", tc.needles)
		}
	}
}

func extractSSEPayload(ev string) string {
	for _, line := range strings.Split(ev, "\n") {
		if strings.HasPrefix(line, "data: ") {
			return strings.TrimPrefix(line, "data: ")
		}
	}
	return ""
}

func TestConvertOpenAIChatToResponses_CustomToolCall(t *testing.T) {
	sseLines := []string{
		`data: {"id":"chatcmpl-custom","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_exec","type":"function","function":{"name":"code_exec","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-custom","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"input\":\"print('hi')\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-custom","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}

	originalReq := []byte(`{"model":"gpt-4o","input":"Run code","tools":[{"type":"custom","name":"code_exec","description":"Execute code"}]}`)

	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)

	events := matchingEvents(allEvents, "response.output_item.done", `"custom_tool_call"`)
	require.NotEmpty(t, events, "should have custom_tool_call output_item.done event")
	for _, event := range events {
		require.Contains(t, event, `"input":"print('hi')"`, "custom tool 完成事件应携带 input")
	}
}

func TestConvertOpenAIChatToResponsesNonStream(t *testing.T) {
	ctx := context.Background()

	chatResponse := `{"id":"chatcmpl-789","object":"chat.completion","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"Hello! How can I help you today?"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}}`
	originalReq := []byte(`{"model":"gpt-4o","input":"Hi","instructions":"Be helpful"}`)
	result, err := ConvertOpenAIChatToResponsesNonStream(ctx, "gpt-4o", originalReq, nil, []byte(chatResponse))
	require.NoError(t, err)
	var response map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(result), &response), "failed to parse result")
	require.Equal(t, "response", response["object"])
	require.Equal(t, "completed", response["status"])
	output, ok := response["output"].([]interface{})
	require.True(t, ok, "output should be an array")
	require.NotEmpty(t, output, "output should have items")
	require.Equal(t, "message", output[0].(map[string]interface{})["type"])
	usage, ok := response["usage"].(map[string]interface{})
	require.True(t, ok, "usage should exist")
	require.Equal(t, float64(10), usage["input_tokens"])
	require.Equal(t, float64(8), usage["output_tokens"])
}

func TestConvertResponsesToOpenAIChatRequest_PrunesToolControlWithoutTools(t *testing.T) {
	input := `{
		"model":"gpt-4o",
		"input":"hi",
		"tool_choice":{"type":"function","name":"lookup"},
		"parallel_tool_calls":true
	}`

	result, err := convertResponsesRequestToOpenAIChat("gpt-4o", []byte(input), false, nil, nil, nil)
	require.NoError(t, err)
	root := gjson.ParseBytes(result)
	require.False(t, root.Get("tool_choice").Exists(), "没有 tools 时应移除 tool_choice")
	require.False(t, root.Get("parallel_tool_calls").Exists(), "没有 tools 时应移除 parallel_tool_calls")
}

func TestConvertResponsesToOpenAIChatRequest_FlattensNamespaceTool(t *testing.T) {
	input := `{
		"model":"gpt-4o",
		"tools":[
			{
				"type":"namespace",
				"name":"functions",
				"tools":[
					{"type":"function","name":"grep","description":"Search","parameters":{"type":"object"}}
				]
			}
		],
		"tool_choice":{"type":"function","namespace":"functions","name":"grep"}
	}`

	result, err := convertResponsesRequestToOpenAIChat("gpt-4o", []byte(input), false, nil, nil, nil)
	require.NoError(t, err)
	root := gjson.ParseBytes(result)

	if root.Get("tools.0.function.name").String() != "functions__grep" {
		t.Fatalf("namespace tool 应拍平为 functions__grep，实际为 %s", root.Get("tools.0.function.name").String())
	}
	if root.Get("tool_choice.function.name").String() != "functions__grep" {
		t.Fatalf("namespace tool_choice 应拍平，实际为 %s", root.Get("tool_choice.function.name").String())
	}
}

func TestConvertResponsesToOpenAIChatRequest_DropsHostedWebSearchTool(t *testing.T) {
	input := `{
		"model":"gpt-4o",
		"tools":[{"type":"web_search","description":"Search the web"}],
		"tool_choice":{"type":"web_search"}
	}`

	var req types.ResponsesRequest
	require.NoError(t, json.Unmarshal([]byte(input), &req))
	result, err := ConvertResponsesRequestToUpstream(ResponsesUpstreamOpenAI, "gpt-4o", []byte(input), false, nil, &req, nil)
	require.NoError(t, err, "内置搜索应降级为丢弃而不是拒绝: %v", err)
	require.False(t, strings.Contains(string(result), "web_search"), "内置搜索工具不应发送给 Chat 上游: %s", result)
	require.False(t, gjson.GetBytes(result, "tool_choice").Exists(), "内置搜索 tool_choice 应一并移除: %s", result)
}

func TestResponsesHostedSearchAndClientFunction(t *testing.T) {
	for _, serviceType := range []string{ResponsesUpstreamOpenAI, ResponsesUpstreamClaude, ResponsesUpstreamGemini, ResponsesUpstreamResponses} {
		for _, toolType := range []string{"web_search", "web_search_preview", "function"} {
			t.Run(serviceType+"/"+toolType, func(t *testing.T) {
				body, err := json.Marshal(map[string]interface{}{
					"model": "test-model", "input": "搜索", "max_output_tokens": 4096,
					"tools": []map[string]interface{}{{"type": toolType, "name": "web_search", "parameters": map[string]interface{}{"type": "object"}}},
				})
				require.NoError(t, err)
				var req types.ResponsesRequest
				require.NoError(t, json.Unmarshal(body, &req))
				result, err := ConvertResponsesRequestToUpstream(serviceType, req.Model, body, false, nil, &req, nil)
				require.NoError(t, err)
				hosted := toolType == "web_search" || toolType == "web_search_preview"
				if hosted && serviceType != ResponsesUpstreamResponses {
					require.False(t, strings.Contains(string(result), `"web_search"`) || strings.Contains(string(result), `"web_search_preview"`), "非原生渠道应丢弃内置搜索定义: %s", result)
					return
				}
				require.True(t, strings.Contains(string(result), "web_search"), "丢失搜索工具定义: %s", result)
			})
		}
	}
}

func TestNativeResponsesSearchOutputPreservesAction(t *testing.T) {
	request := []byte(`{"model":"test-model","input":"搜索","tools":[{"type":"web_search"}]}`)
	response := []byte(`{"id":"response_1","object":"response","output":[{"id":"search_1","type":"web_search_call","status":"completed","action":{"type":"search","query":"Go"}}]}`)
	converted, err := ConvertUpstreamResponseToResponses(ResponsesUpstreamResponses, request, response, "session_1")
	require.NoError(t, err)
	require.Falsef(t, len(converted.Output) != 1, "原生搜索项丢失: %+v", converted.Output)
	action, ok := converted.Output[0].Action.(map[string]interface{})
	if !ok || action["type"] != "search" || action["query"] != "Go" {
		t.Fatalf("原生响应解析丢失搜索动作: %+v", converted.Output[0])
	}
}

func TestResponsesDynamicHostedSearchDegradesForNonNativeUpstreams(t *testing.T) {
	for _, serviceType := range []string{ResponsesUpstreamOpenAI, ResponsesUpstreamClaude, ResponsesUpstreamGemini} {
		for _, tc := range []struct{ body, wantText string }{
			{`{"model":"test-model","max_output_tokens":4096,"input":[{"type":"tool_search_call","call_id":"load-tools","arguments":"{}"},{"type":"tool_search_output","call_id":"load-tools","tools":[{"type":"web_search"}]},{"role":"user","content":"继续"}]}`, "继续"},
			{`{"model":"test-model","max_output_tokens":4096,"input":"搜索","tools":[{"type":"namespace","name":"search","tools":[{"type":"web_search_preview"}]}]}`, "搜索"},
		} {
			var req types.ResponsesRequest
			require.NoError(t, json.Unmarshal([]byte(tc.body), &req))
			result, err := ConvertResponsesRequestToUpstream(serviceType, req.Model, []byte(tc.body), false, nil, &req, nil)
			require.NoError(t, err, "%s 应丢弃动态内置搜索并继续: %v", serviceType, err)
			require.False(t, strings.Contains(string(result), "web_search") || strings.Contains(string(result), "tool_search"), "%s 不应把内置搜索或悬空 tool_search 发给上游: %s", serviceType, result)
			require.True(t, strings.Contains(string(result), tc.wantText), "%s 丢失降级后的用户消息: %s", serviceType, result)
		}
	}
}

func TestResponsesHostedSearchHistoryDroppedFromSession(t *testing.T) {
	sess := &types.Session{Messages: []types.ResponsesItem{
		{Type: "message", Role: "user", Content: "第一次"},
		{Type: "web_search_call", CallID: "ws_1", Action: map[string]interface{}{"type": "search", "query": "Go"}},
		{Type: "message", Role: "assistant", Content: "上一次结果"},
	}}
	for _, serviceType := range []string{ResponsesUpstreamOpenAI, ResponsesUpstreamClaude, ResponsesUpstreamGemini} {
		body := []byte(`{"model":"test-model","max_output_tokens":4096,"input":"继续"}`)
		var req types.ResponsesRequest
		require.NoError(t, json.Unmarshal(body, &req))
		result, err := ConvertResponsesRequestToUpstream(serviceType, req.Model, body, false, sess, &req, nil)
		require.NoError(t, err, "%s 应丢弃会话中的内置搜索历史: %v", serviceType, err)
		require.False(t, strings.Contains(string(result), "web_search"), "%s 把内置搜索历史发给了上游: %s", serviceType, result)
		require.True(t, strings.Contains(string(result), "继续"), "%s 丢失降级后的用户输入: %s", serviceType, result)
	}
}

func TestResponsesHostedSearchKeepsOtherToolsAndNamespaceChildren(t *testing.T) {
	body := []byte(`{
		"model":"test-model","max_output_tokens":4096,"input":"搜索",
		"tools":[
			{"type":"web_search"},
			{"type":"function","name":"local","parameters":{"type":"object"}},
			{"type":"namespace","name":"ns","tools":[
				{"type":"web_search_preview"},
				{"type":"function","name":"child","parameters":{"type":"object"}}
			]}
		],
		"tool_choice":{"type":"web_search"},
		"parallel_tool_calls":false
	}`)
	var req types.ResponsesRequest
	require.NoError(t, json.Unmarshal(body, &req))
	result, err := ConvertResponsesRequestToUpstream(ResponsesUpstreamOpenAI, req.Model, body, false, nil, &req, nil)
	require.NoError(t, err)
	root := gjson.ParseBytes(result)
	require.False(t, strings.Contains(string(result), "web_search"), "内置搜索应被移除: %s", result)
	require.False(t, !strings.Contains(string(result), "local") || !strings.Contains(string(result), "child"), "普通工具与 namespace 子工具应保留: %s", result)
	require.False(t, root.Get("tool_choice").Exists(), "内置搜索 tool_choice 应被移除: %s", result)
	require.False(t, root.Get("parallel_tool_calls").Bool() != false || !root.Get("parallel_tool_calls").Exists(), "仍有普通工具时应保留 parallel_tool_calls: %s", result)
}

func TestConvertResponsesToOpenAIChatRequest_StringifiesToolOutputContent(t *testing.T) {
	input := `{
		"model":"gpt-4o",
		"input":[
			{"type":"custom_tool_call_output","call_id":"call_exec","content":{"ok":true,"files":["a.go"]}}
		]
	}`

	result, err := convertResponsesRequestToOpenAIChat("gpt-4o", []byte(input), false, nil, nil, nil)
	require.NoError(t, err)
	root := gjson.ParseBytes(result)

	if root.Get("messages.0.role").String() != "tool" {
		t.Fatalf("应转换为 tool message，实际为 %s", root.Get("messages.0.role").String())
	}
	if root.Get("messages.0.content").Type != gjson.String {
		t.Fatalf("tool message content 应为字符串，实际为 %s", root.Get("messages.0.content").Type.String())
	}
	if root.Get("messages.0.content").String() != `{"ok":true,"files":["a.go"]}` {
		t.Fatalf("tool message content 不匹配，实际为 %s", root.Get("messages.0.content").String())
	}
}

// chatUsageToResponsesInput 跑一遍非流式转换，返回 usage.input_tokens 与 cached_tokens。
func chatUsageToResponsesInput(t *testing.T, usageJSON string) (int64, int64) {
	t.Helper()
	chatResponse := `{"id":"chatcmpl-usage","object":"chat.completion","created":1,"model":"gpt-4o",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
		`"usage":` + usageJSON + `}`
	result, convertErr := ConvertOpenAIChatToResponsesNonStream(
		context.Background(), "gpt-4o",
		[]byte(`{"model":"gpt-4o","input":"Hi"}`), nil, []byte(chatResponse), nil,
	)
	require.NoError(t, convertErr)
	root := gjson.Parse(result)
	return root.Get("usage.input_tokens").Int(), root.Get("usage.input_tokens_details.cached_tokens").Int()
}

// OpenAI 语义 cached_tokens ⊆ prompt_tokens：Responses 出口的 input_tokens 必须是扣除后余量。
func TestConvertOpenAIChatToResponsesNonStream_SubsetCachedSubtracted(t *testing.T) {
	input, cached := chatUsageToResponsesInput(t,
		`{"prompt_tokens":1000,"completion_tokens":20,"total_tokens":1020,"prompt_tokens_details":{"cached_tokens":900}}`)
	assert.False(t, input != 100, "input_tokens 应为 1000-900=100，实际 %d", input)
	assert.False(t, cached != 900, "cached_tokens 应为 900，实际 %d", cached)
}

// 少数兼容网关两套字段一起发：prompt_tokens/cached_tokens 之外还给一个同为总量的
// input_tokens。此时不能让 Claude 分支把已减好的值覆盖回总量，否则客户端求和又双计。
func TestConvertOpenAIChatToResponsesNonStream_MixedStyleKeepsSubtractedInput(t *testing.T) {
	input, _ := chatUsageToResponsesInput(t,
		`{"prompt_tokens":1000,"completion_tokens":20,"input_tokens":1000,"prompt_tokens_details":{"cached_tokens":900}}`)
	assert.False(t, input != 100, "混合形态下 input_tokens 应保持已减值 100，实际 %d（被总量覆盖回去了）", input)
}

// 纯 Anthropic 形态：input_tokens 本就是 uncached 余量，必须原样采用，不得再减。
func TestConvertOpenAIChatToResponsesNonStream_AnthropicStyleNotSubtracted(t *testing.T) {
	input, _ := chatUsageToResponsesInput(t,
		`{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":900}`)
	assert.False(t, input != 100, "input_tokens 应保持 100（不得双减），实际 %d", input)
}

func TestConvertOpenAIChatToResponses_CustomToolCallEventConsistency(t *testing.T) {
	// 回归：自定义工具经 chat 上游流式转换时，同一调用曾出现 added/delta 为
	// function_call 事件、done/completed 为 custom_tool_call 事件的混发，内容安全
	// 流式检查按"同一工具调用的参数类型发生变化"中断整个响应。
	// 修复后全链路必须对同一调用只发一种类型的事件。
	sseLines := []string{
		`data: {"id":"chatcmpl-custom2","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_exec2","type":"function","function":{"name":"code_exec","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-custom2","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"input\":\"ls -la\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-custom2","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}

	originalReq := []byte(`{"model":"gpt-4o","input":"List files","tools":[{"type":"custom","name":"code_exec","description":"Execute code"}]}`)

	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)

	for _, name := range []string{"response.output_item.added", "response.completed"} {
		require.NotEmpty(t, matchingEvents(allEvents, name, `"custom_tool_call"`), "自定义工具缺少 %s", name)
	}
	require.Empty(t, matchingEvents(allEvents, "response.output_item.added", `"function_call"`))
	for _, name := range []string{"response.function_call_arguments.delta", "response.function_call_arguments.done"} {
		require.Empty(t, matchingEvents(allEvents, name), "自定义工具不应混发 %s", name)
	}
	events := matchingEvents(allEvents, "response.custom_tool_call_input.done")
	require.NotEmpty(t, events)
	for _, event := range events {
		require.Contains(t, event, `"input":"ls -la"`, "应携带还原后的自由文本 input")
	}
}

func TestConvertOpenAIChatToResponses_LateToolNamePreservesCustomType(t *testing.T) {
	// 等待后到的名称后再创建条目，完整保留 custom 身份。
	sseLines := []string{
		`data: {"id":"chatcmpl-late","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_late","type":"function","function":{"name":"","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-late","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"code_exec","arguments":"{\"input\":\"hi\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-late","object":"chat.completion.chunk","created":1234567890,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}

	originalReq := []byte(`{"model":"gpt-4o","input":"Run","tools":[{"type":"custom","name":"code_exec","description":"Execute code"}]}`)

	allEvents := collectChatResponses("gpt-4o", originalReq, sseLines)

	for _, ev := range allEvents {
		assert.False(t, strings.Contains(ev, "function_call"), "custom 工具不应先按 function_call 交付，事件: %s", ev)
	}
	assert.False(t, !hasEvent(allEvents, "response.custom_tool_call_input.done"), "后到名称的 custom 工具应以 custom_tool_call_input.done 收尾")
}

func collectChatResponses(model string, request []byte, lines []string) []string {
	var state ResponsesStreamState
	var events []string
	for _, line := range lines {
		events = append(events, ConvertOpenAIChatToResponses(context.Background(), model, request, nil, []byte(line), &state)...)
	}
	return events
}

func matchingEvents(events []string, needles ...string) []string {
	var matches []string
	for _, event := range events {
		matched := true
		for _, needle := range needles {
			matched = matched && strings.Contains(event, needle)
		}
		if matched {
			matches = append(matches, event)
		}
	}
	return matches
}

func hasEvent(events []string, needle string) bool {
	return len(matchingEvents(events, needle)) > 0
}
