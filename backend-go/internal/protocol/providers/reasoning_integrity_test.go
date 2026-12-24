package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/types"

	"github.com/stretchr/testify/require"
)

var reasoningTestScope = ReasoningCacheScope("reasoning-test", &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://api.example.com", ServiceType: "openai"}}, "reasoning-model")

func newReasoningContext(method, url string, body []byte, ctx context.Context) RequestInput {
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	return RequestInput{Ctx: req.Context(), Method: req.Method, Path: req.URL.Path, Header: req.Header, Body: body, ConversationID: "reasoning-test"}
}

func TestOpenAIReasoning_PreservesIndependentContent(t *testing.T) {
	for _, content := range []string{"你好", "你好，我需要分析", "你好，我需要分析\n答案", "<think>这是代码示例</think>"} {
		t.Run(content, func(t *testing.T) {
			body, err := json.Marshal(map[string]interface{}{
				"choices": []interface{}{map[string]interface{}{
					"message":       map[string]string{"role": "assistant", "reasoning_content": "你好，我需要分析", "content": content},
					"finish_reason": "stop",
				}},
			})
			require.NoError(t, err)
			response, err := (&OpenAIProvider{}).ConvertToClaudeResponse(&types.ProviderResponse{Body: body})
			require.NoError(t, err)
			require.Falsef(t, len(response.Content) != 2 || response.Content[0].Thinking != "你好，我需要分析" || response.Content[1].Text != content, "思考与正文应独立保留：%+v", response.Content)
			require.False(t, response.Content[0].Signature != "", "不能伪造 Claude 签名")
		})
	}
}

func TestEmbeddedReasoning_EveryChunkBoundary(t *testing.T) {
	for _, tag := range []string{"think", "thinking", "THINK"} {
		text := "前文<" + tag + ">思考</" + tag + ">答案<thi"
		for split := 0; split <= len(text); split++ {
			parser := embeddedReasoningParser{}
			parts := append(parser.feed(text[:split]), parser.feed(text[split:])...)
			tail, err := parser.finish()
			require.NoError(t, err, "tag=%s split=%d: %v", tag, split, err)
			var visible, reasoning strings.Builder
			for _, part := range append(parts, tail...) {
				if part.thinking {
					reasoning.WriteString(part.text)
				} else {
					visible.WriteString(part.text)
				}
			}
			if visible.String() != "前文答案<thi" || reasoning.String() != "思考" {
				t.Fatalf("tag=%s split=%d 正文=%q 推理=%q", tag, split, visible.String(), reasoning.String())
			}
		}
	}
}

func TestOpenAIReasoning_StreamModesAndSplitTags(t *testing.T) {
	for _, mode := range []struct {
		name string
		hide bool
	}{{name: "preserve"}, {name: "hide", hide: true}} {
		t.Run(mode.name, func(t *testing.T) {
			state := newChatToClaudeStreamState()
			state.hideReasoning = mode.hide
			state.parseEmbeddedReasoning = true
			var events strings.Builder
			for _, content := range []string{"<thi", "nk>思考</thi", "nk>答案"} {
				body, err := json.Marshal(map[string]interface{}{
					"model": "reasoning-model", "choices": []interface{}{map[string]interface{}{"delta": map[string]string{"content": content}}},
				})
				require.NoError(t, err)
				for _, event := range state.ProcessLine("data: " + string(body)) {
					events.WriteString(event)
				}
			}
			for _, event := range state.ProcessLine(`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`) {
				events.WriteString(event)
			}
			for _, event := range state.ProcessLine("data: [DONE]") {
				events.WriteString(event)
			}
			got := events.String()
			require.Falsef(t, state.Failed() || !strings.Contains(got, `"text":"答案"`) || strings.Count(got, "event: message_stop") != 1, "流式收尾或正文错误：%v\n%s", state.streamError, got)
			require.False(t, strings.Contains(got, `"type":"thinking_delta"`) == mode.hide || strings.Contains(got, "<thi"), "思考输出模式错误：%s", got)
			require.False(t, !mode.hide && !strings.Contains(got, `"thinking":"思考"`), "思考原文丢失：%s", got)
		})
	}
}

func TestEmbeddedReasoning_UnclosedIsExplicitError(t *testing.T) {
	if _, _, err := splitEmbeddedReasoning("<think>未闭合</thi"); err == nil {
		t.Fatal("非流式未闭合标签应报错")
	}
	state := newChatToClaudeStreamState()
	state.parseEmbeddedReasoning = true
	state.ProcessLine(`data: {"model":"test","choices":[{"delta":{"content":"<think>未闭合"}}]}`)
	state.ProcessLine("data: [DONE]")
	require.False(t, !state.Failed() || state.messageStopEmitted, "流式未闭合标签不能伪造成功收尾")
}

func TestOpenAIReasoning_DedicatedFieldTakesPrecedence(t *testing.T) {
	response, err := (&OpenAIProvider{parseEmbeddedReasoning: true}).ConvertToClaudeResponse(&types.ProviderResponse{Body: []byte(`{
		"choices":[{"message":{"role":"assistant","reasoning_content":"原始思考","content":"<think>重复思考</think>答案"},"finish_reason":"stop"}]
	}`)})
	require.NoError(t, err)
	require.Falsef(t, len(response.Content) != 2 || response.Content[0].Thinking != "原始思考" || response.Content[1].Text != "答案", "独立推理字段不能与嵌入副本拼接：%+v", response.Content)
	state := newChatToClaudeStreamState()
	state.parseEmbeddedReasoning = true
	state.ProcessLine(`data: {"model":"test","choices":[{"delta":{"reasoning_content":"原始思考"}}]}`)
	state.ProcessLine(`data: {"model":"test","choices":[{"delta":{"content":"<think>重复思考</think>答案"}}]}`)
	require.False(t, state.hasEmbeddedReasoning || !state.hasDedicatedReasoning || state.Failed(), "流式不能把独立推理与嵌入副本混为一份原文")
}

func TestEmbeddedReasoning_TailPrecedesToolCall(t *testing.T) {
	state := newChatToClaudeStreamState()
	state.parseEmbeddedReasoning = true
	state.ProcessLine(`data: {"model":"test","choices":[{"delta":{"content":"正文<thi"}}]}`)
	events := state.ProcessLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"Read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	joined := strings.Join(events, "")
	textIndex, toolIndex := -1, -1
	for index, line := range strings.Split(joined, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event struct {
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
			ContentBlock struct {
				Type string `json:"type"`
			} `json:"content_block"`
		}
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event))
		if event.Delta.Type == "text_delta" && strings.HasSuffix(event.Delta.Text, "<thi") {
			textIndex = index
		}
		if event.ContentBlock.Type == "tool_use" {
			toolIndex = index
		}
	}
	require.Falsef(t, state.Failed() || textIndex < 0 || toolIndex < 0 || textIndex > toolIndex, "正文尾部必须在工具调用前下发：%v\n%s", state.streamError, joined)
}

func TestReasoningCache_IsolatesConversationAndSource(t *testing.T) {
	cache := NewReasoningCache()
	defer cache.Close()
	up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "channel-a", ServiceType: "openai", BaseURL: "https://api.example.com"}}
	scope := ReasoningCacheScope("conversation-a", up, "model-a")
	message := types.OpenAIMessage{Role: "assistant", Content: "相同答案"}
	cache.StoreAssistantMessage(message, "原始思考", scope)
	otherChannel := up.Clone()
	otherChannel.ID = "channel-b"
	for _, other := range []string{
		ReasoningCacheScope("conversation-b", up, "model-a"),
		ReasoningCacheScope("conversation-a", otherChannel, "model-a"),
		ReasoningCacheScope("conversation-a", up, "model-b"),
		ReasoningCacheScope("", up, "model-a"),
	} {
		if got := cache.LookupAssistantMessage(message, other); got != "" {
			t.Fatalf("缓存不能跨会话或来源使用：%q", got)
		}
	}
	if got := cache.LookupAssistantMessage(message, scope); got != "原始思考" {
		t.Fatalf("同范围应恢复原文：%q", got)
	}
	cache.StoreAssistantMessage(message, "另一轮不同思考", scope)
	if got := cache.LookupAssistantMessage(message, scope); got != "" {
		t.Fatalf("存在歧义不能猜测原文：%q", got)
	}
}

func TestOpenAIReasoning_ConfigurationAndExplicitRoundTrip(t *testing.T) {
	up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://api.example.com", ServiceType: "openai"}, UpstreamReasoning: config.UpstreamReasoning{ReasoningOutputMode: "hide", ParseEmbeddedReasoning: true}}
	provider := &OpenAIProvider{}
	c := newReasoningContext(http.MethodPost, "/v1/messages", []byte(`{"model":"reasoning-model","messages":[]}`), nil)
	req, err := buildReasoningTestRequest(provider, c, up)
	require.NoError(t, err)
	defer req.Body.Close()
	require.False(t, !provider.hideReasoning || !provider.parseEmbeddedReasoning || provider.reasoningScope == "", "请求构造必须保存输出选项和会话来源")
	up.ReasoningOutputMode = "unknown"
	if _, err := provider.BuildRequest(RequestInput{Ctx: context.Background(), Body: []byte(`{}`)}, up, "fixture"); err == nil {
		t.Fatal("未知模式必须报错")
	}
	up.ReasoningOutputMode = "preserve"
	up.RequireReasoningContent = true
	c = newReasoningContext(http.MethodPost, "/v1/messages", []byte(`{
		"model":"reasoning-model","messages":[{"role":"assistant","content":[
			{"type":"thinking","thinking":"  完整原文\n"},{"type":"text","text":"答案"}
		]}]
	}`), nil)
	req, err = buildReasoningTestRequest(provider, c, up)
	require.NoError(t, err)
	defer req.Body.Close()
	var payload types.OpenAIRequest
	require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
	require.False(t, payload.Messages[0].ReasoningContent != "  完整原文\n", "不能修剪原始推理：%q", payload.Messages[0].ReasoningContent)
}

func TestReasoningCache_AmbiguousToolIDCannotUseAnotherID(t *testing.T) {
	cache := NewReasoningCache()
	defer cache.Close()
	message := types.OpenAIMessage{
		Role: "assistant", Content: "原始正文",
		ToolCalls: []types.OpenAIToolCall{{ID: "call_reused"}, {ID: "call_unique"}},
	}
	cache.StoreAssistantMessage(message, "第一轮思考", reasoningTestScope)
	cache.StoreAssistantMessage(types.OpenAIMessage{
		Role: "assistant", Content: "另一轮正文",
		ToolCalls: []types.OpenAIToolCall{{ID: "call_reused"}},
	}, "另一轮思考", reasoningTestScope)
	message.Content = "压缩后的正文"
	if got := cache.LookupAssistantMessage(message, reasoningTestScope); got != "" {
		t.Fatalf("一个工具 ID 有歧义时，不能借另一个 ID 猜测原文：%q", got)
	}
}

func TestReasoningCache_OversizedConflictInvalidatesOldValue(t *testing.T) {
	cache := newReasoningCache(2)
	defer cache.Close()
	cache.maxBytes = 8
	cache.put("key", "old")
	cache.put("key", "oversized different reasoning")
	if value, exists := cache.lookup("key"); !exists || value != "" {
		t.Fatalf("新推理过大也不能保留旧推理造成误恢复：value=%q exists=%v", value, exists)
	}
}

func TestReasoningCache_InjectedPerProviderIsolation(t *testing.T) {
	first, second := NewReasoningCache(), NewReasoningCache()
	defer first.Close()
	defer second.Close()

	up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "ch-1", BaseURL: "https://api.example.com", ServiceType: "openai"}}
	up.RequireReasoningContent = true

	// 先通过 first 缓存写入一轮推理内容。
	writer := &OpenAIProvider{}
	initInput := newReasoningContext(http.MethodPost, "/v1/messages", []byte(`{"model":"reasoning-model","messages":[{"role":"user","content":"hi"}]}`), nil)
	initInput.ReasoningCache = first
	_, err := buildReasoningTestRequest(writer, initInput, up)
	require.NoError(t, err)
	respBody := []byte(`{"choices":[{"message":{"role":"assistant","reasoning_content":"独立缓存思考","content":"答案"},"finish_reason":"stop"}]}`)
	_, err = writer.ConvertToClaudeResponse(&types.ProviderResponse{Body: respBody})
	require.NoError(t, err)

	nextBody := []byte(`{"model":"reasoning-model","messages":[{"role":"assistant","content":[{"type":"text","text":"答案"}]}]}`)
	// 使用 first 缓存的新 provider 可以恢复推理内容。
	firstInput := newReasoningContext(http.MethodPost, "/v1/messages", nextBody, nil)
	firstInput.ReasoningCache = first
	req1, err := buildReasoningTestRequest(&OpenAIProvider{}, firstInput, up)
	require.NoError(t, err)
	defer req1.Body.Close()
	var payload1 types.OpenAIRequest
	require.NoError(t, json.NewDecoder(req1.Body).Decode(&payload1))
	require.Equal(t, "独立缓存思考", payload1.Messages[0].ReasoningContent)

	// 使用 second 独立缓存的 provider 不应读到 first 的缓存，且在 RequireReasoningContent 下显式报错。
	secondInput := newReasoningContext(http.MethodPost, "/v1/messages", nextBody, nil)
	secondInput.ReasoningCache = second
	_, err = buildReasoningTestRequest(&OpenAIProvider{}, secondInput, up)
	require.Error(t, err)
}

func buildReasoningTestRequest(provider Provider, input RequestInput, up *config.UpstreamConfig) (*http.Request, error) {
	outcome, err := provider.BuildRequest(input, up, "fixture")
	if err != nil {
		return nil, err
	}
	return outcome.Request, nil
}
