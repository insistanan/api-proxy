// 验证 Provider 最终请求的可重放载荷、凭据归属与输入错误。
package providers

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/types"
)

const sampleClaudeBody = `{"model":"claude-3-5-sonnet","max_tokens":128,"stream":false,"system":"你是测试","messages":[{"role":"user","content":"ping"}]}`

// 会话链必须使用显式注入的存储，并遵守会话删除后拒绝回填的租约。
func TestMessagesResponsesChain_InjectedStoreAndLease(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		t.Run(map[bool]string{true: "允许回填", false: "删除后拒绝回填"}[allowed], func(t *testing.T) {
			chains := session.NewResponseChainManager(time.Hour)
			t.Cleanup(chains.ClearAll)
			up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://example.test", ServiceType: "responses"}, UpstreamModelRouting: config.UpstreamModelRouting{EnablePreviousResponseID: true}}
			ctx := WithCacheLease(context.Background(), func(write func()) bool {
				if allowed {
					write()
				}
				return allowed
			})
			input := RequestInput{Ctx: ctx, Chains: chains, ConversationID: t.Name(), Body: []byte(`{"model":"m","messages":[{"role":"user","content":"question"}]}`)}
			provider := &MessagesResponsesProvider{}
			first, err := provider.BuildRequest(input, up, "key")
			require.NoError(t, err)
			require.NoError(t, first.Request.Body.Close())
			_, err = provider.ConvertToClaudeResponse(&types.ProviderResponse{Body: []byte(`{"id":"resp-first","status":"completed","model":"m","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}]}`)})
			require.NoError(t, err)
			input.Body = []byte(`{"model":"m","messages":[{"role":"user","content":"question"},{"role":"assistant","content":"answer"},{"role":"user","content":"next"}]}`)
			next, err := (&MessagesResponsesProvider{}).BuildRequest(input, up, "key")
			require.NoError(t, err)
			body := assertRequestBodyReplay(t, next.Request)
			if allowed {
				require.Equal(t, "resp-first", gjson.GetBytes(body, "previous_response_id").String())
				require.Len(t, gjson.GetBytes(body, "input").Array(), 1)
			} else {
				require.False(t, gjson.GetBytes(body, "previous_response_id").Exists())
				require.Len(t, gjson.GetBytes(body, "input").Array(), 3)
			}
		})
	}
}

func TestMessagesBuildRequest_InlineSystemMessage(t *testing.T) {
	body := []byte(`{"model":"claude","max_tokens":4096,"stream":true,"system":[{"type":"text","text":"基础指令"}],"messages":[{"role":"user","content":"问题"},{"role":"system","content":[{"type":"text","text":"环境指令","cache_control":{"type":"ephemeral"}}]},{"role":"assistant","content":"历史回复"},{"role":"user","content":"追问"},{"role":"system","content":"更新指令"}]}`)
	for _, tc := range []struct {
		target string
		paths  map[string]string
	}{
		{"claude", map[string]string{
			"system.0.text": "基础指令", "messages.0.role": "user", "messages.1.role": "system",
			"messages.1.content.0.text": "环境指令", "messages.1.content.0.cache_control.type": "ephemeral",
			"messages.4.content": "更新指令",
		}},
		{"openai", map[string]string{
			"messages.0.content": "基础指令", "messages.1.role": "user", "messages.2.role": "system",
			"messages.2.content": "环境指令", "messages.3.role": "assistant", "messages.5.content": "更新指令",
		}},
		{"responses", map[string]string{
			"instructions": "基础指令", "input.0.role": "user", "input.1.role": "developer",
			"input.1.content.0.text": "环境指令", "input.2.role": "assistant",
			"input.4.role": "developer", "input.4.content.0.text": "更新指令",
		}},
		{"gemini", map[string]string{
			"systemInstruction.parts.0.text": "基础指令\n\n环境指令\n\n更新指令",
			"contents.#":                     "3", "contents.0.parts.0.text": "问题", "contents.1.role": "model",
			"contents.2.parts.0.text": "追问",
		}},
	} {
		t.Run(tc.target, func(t *testing.T) {
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: tc.target}, UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: true}}
			outcome, err := GetProvider(tc.target).BuildRequest(RequestInput{
				Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages", Body: body,
			}, upstream, "fixture")
			require.NoError(t, err)
			sent := assertRequestBodyReplay(t, outcome.Request)
			for path, expected := range tc.paths {
				require.Equal(t, expected, gjson.GetBytes(sent, path).String(), path)
			}
		})
	}
}

// 工具结果合并会改变载荷长度；首次发送及多次重放必须使用合并后的同一份内容。
func TestClaudeProviderBuildRequest_FinalBodyIsReplayable(t *testing.T) {
	toolBody := `{"model":"claude-3-5-sonnet","max_tokens":128,"stream":true,"safeguards":{"enabled":true},"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tool-1","name":"read_file","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-1","content":"输出"},{"type":"text","text":"补充文本"}]}]}`
	cases := []struct {
		name     string
		body     string
		disguise bool
		merged   bool
	}{
		{name: "关闭伪装合并工具结果", body: toolBody, merged: true},
		{name: "开启伪装合并工具结果", body: toolBody, disguise: true, merged: true},
		{name: "关闭伪装普通请求", body: sampleClaudeBody},
		{name: "开启伪装普通请求", body: sampleClaudeBody, disguise: true},
		{name: "空请求体"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headers := http.Header{}
			headers.Set("Content-Length", "999999")
			headers.Set("X-Claude-Code-Session-Id", "session-test")
			identityMode := config.ClientIdentityAPI
			if tc.disguise {
				identityMode = config.ClientIdentityClaudeCode
			}
			outcome, err := (&ClaudeProvider{}).BuildRequest(RequestInput{
				Ctx:      context.Background(),
				Method:   http.MethodPost,
				Path:     "/v1/messages",
				RawQuery: "beta=true",
				Header:   headers,
				Body:     []byte(tc.body),
			}, &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ClientIdentityMode: identityMode}, UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: true}}, "sk-test")
			require.NoError(t, err)
			body := assertRequestBodyReplay(t, outcome.Request)
			require.Empty(t, outcome.Request.Header.Get("Content-Length"))
			require.Equal(t, "beta=true", outcome.Request.URL.RawQuery)
			require.Equal(t, "999999", headers.Get("Content-Length"), "不能修改客户端请求头")
			if tc.merged {
				blocks := gjson.GetBytes(body, "messages.1.content").Array()
				require.Len(t, blocks, 1, "首次发送也必须应用工具结果合并")
				require.Equal(t, "tool_result", blocks[0].Get("type").String())
				require.Contains(t, blocks[0].Get("content").String(), "补充文本")
				require.True(t, gjson.GetBytes(body, "safeguards.enabled").Bool())
			}
		})
	}
}

// 工具结果 is_error 与图片在各目标协议中的表达。
func TestToolResultErrorAndImagesAcrossTargets(t *testing.T) {
	errorBody := `{"model":"claude","max_tokens":128,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"read_file","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"boom"}]}]}`
	for _, target := range []string{"openai", "responses", "gemini"} {
		t.Run(target+"/is_error", func(t *testing.T) {
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: target}, UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: true}}
			outcome, err := GetProvider(target).BuildRequest(RequestInput{
				Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages", Body: []byte(errorBody),
			}, upstream, "fixture")
			require.NoError(t, err)
			sent := assertRequestBodyReplay(t, outcome.Request)
			switch target {
			case "openai":
				require.Equal(t, "tool", gjson.GetBytes(sent, "messages.1.role").String())
				require.Equal(t, "Error: boom", gjson.GetBytes(sent, "messages.1.content").String())
			case "responses":
				require.Equal(t, "t1", gjson.GetBytes(sent, "input.1.call_id").String())
				require.Equal(t, "Error: boom", gjson.GetBytes(sent, "input.1.output").String())
			case "gemini":
				require.True(t, gjson.GetBytes(sent, "contents.1.parts.0.functionResponse.response.error").Bool())
				require.Equal(t, "boom", gjson.GetBytes(sent, "contents.1.parts.0.functionResponse.response.content").String())
			}
		})
	}

	// Responses 的 function_call_output 支持内容数组，图片工具结果改为多模态输出。
	imageBody := `{"model":"claude","max_tokens":128,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"read_file","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"see"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AQID"}}]}]}]}`
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: "responses"}, UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: true}}
	outcome, err := GetProvider("responses").BuildRequest(RequestInput{
		Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages", Body: []byte(imageBody),
	}, upstream, "fixture")
	require.NoError(t, err)
	sent := assertRequestBodyReplay(t, outcome.Request)
	require.Len(t, gjson.GetBytes(sent, "input.1.output").Array(), 2)
	require.Equal(t, "input_text", gjson.GetBytes(sent, "input.1.output.0.type").String())
	require.Equal(t, "input_image", gjson.GetBytes(sent, "input.1.output.1.type").String())

	// Gemini 3 起 functionResponse.parts 承载工具结果中的内联图片，response 只保留文本。
	geminiUpstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: "gemini"}, UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheInjection: true}}
	outcome, err = GetProvider("gemini").BuildRequest(RequestInput{
		Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages", Body: []byte(imageBody),
	}, geminiUpstream, "fixture")
	require.NoError(t, err)
	sent = assertRequestBodyReplay(t, outcome.Request)
	functionResponse := gjson.GetBytes(sent, "contents.1.parts.0.functionResponse")
	require.Equal(t, "read_file", functionResponse.Get("name").String())
	require.JSONEq(t, `{"content":"see"}`, functionResponse.Get("response").Raw)
	require.JSONEq(t, `[{"inlineData":{"mimeType":"image/png","data":"AQID"}}]`, functionResponse.Get("parts").Raw)
}

func assertRequestBodyReplay(t *testing.T, req *http.Request) []byte {
	t.Helper()
	if req.Body == nil {
		require.Zero(t, req.ContentLength)
		require.Nil(t, req.GetBody)
		return []byte{}
	}
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.NoError(t, req.Body.Close())
	require.Equal(t, int64(len(body)), req.ContentLength)
	require.NotNil(t, req.GetBody)
	for attempt := 0; attempt < 2; attempt++ {
		replay, err := req.GetBody()
		require.NoError(t, err)
		replayed, err := io.ReadAll(replay)
		require.NoError(t, err)
		require.NoError(t, replay.Close())
		require.Equal(t, body, replayed, "首次发送与重放的请求体必须逐字节一致")
	}
	return body
}

func TestBuildUpstreamRequest_AntigravityKeepsInstructionsOnReplay(t *testing.T) {
	for _, tc := range []struct {
		provider              RequestBuilder
		protocol, path, body  string
		prefix, rules, prompt string
	}{
		{&ClaudeProvider{}, "claude", "/v1/messages",
			`{"model":"test","max_tokens":128,"system":"You are an AI agent running in OpenCode.\nKeep tools.","messages":[{"role":"user","content":"hello"}]}`,
			"system.0.text", "system.1.text", "messages.0.content.0.text"},
		{&ResponsesProvider{}, "responses", "/v1/responses",
			`{"model":"test","instructions":"You are an AI agent running in OpenCode.\nKeep tools.","input":"hello"}`,
			"instructions", "instructions", "input"},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
				BaseURL: "https://example.test", ServiceType: tc.protocol, ClientIdentityMode: config.ClientIdentityAntigravity,
			}}
			outcome, err := BuildUpstreamRequest(tc.provider, RequestInput{
				Ctx: context.Background(), Method: http.MethodPost, Path: tc.path, Body: []byte(tc.body),
			}, upstream, "fixture")
			require.NoError(t, err)
			body := assertRequestBodyReplay(t, outcome.Request)
			require.Contains(t, outcome.Request.UserAgent(), "antigravity/cli/")
			require.True(t, strings.HasPrefix(gjson.GetBytes(body, tc.prefix).String(), "<identity>"))
			require.True(t, strings.HasSuffix(gjson.GetBytes(body, tc.rules).String(), "You are an AI agent.\nKeep tools."))
			require.Equal(t, "hello", gjson.GetBytes(body, tc.prompt).String())
			if tc.protocol == "claude" {
				require.Equal(t, "ephemeral", gjson.GetBytes(body, "system.1.cache_control.type").String())
				require.Equal(t, "ephemeral", gjson.GetBytes(body, "messages.0.content.0.cache_control.type").String())
			}
		})
	}
}

func TestBuildUpstreamRequest_AntigravityAfterChannelOverrides(t *testing.T) {
	for _, tc := range []struct{ target, key, value string }{
		{"responses", "instructions", "You are an AI agent running in OpenCode.\nKeep channel rules."},
		{"gemini", "cachedContent", "cachedContents/test"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			upstream := &config.UpstreamConfig{
				UpstreamIdentity:    config.UpstreamIdentity{BaseURL: "https://example.test", ServiceType: tc.target, ClientIdentityMode: config.ClientIdentityAntigravity},
				UpstreamExtraParams: config.UpstreamExtraParams{ExtraParams: map[string]string{tc.key: tc.value}},
			}
			outcome, err := BuildUpstreamRequest(GetProvider(tc.target), RequestInput{
				Ctx: context.Background(), Method: http.MethodPost, Path: "/v1/messages",
				Body: []byte(`{"model":"test","max_tokens":128,"messages":[{"role":"user","content":"hello"}]}`),
			}, upstream, "fixture")
			require.NoError(t, err)
			body := assertRequestBodyReplay(t, outcome.Request)
			require.Contains(t, outcome.Request.UserAgent(), "antigravity/cli/")
			if tc.target == "gemini" {
				require.Equal(t, tc.value, gjson.GetBytes(body, tc.key).String())
				require.False(t, gjson.GetBytes(body, "systemInstruction").Exists())
				return
			}
			instructions := gjson.GetBytes(body, tc.key).String()
			require.True(t, strings.HasPrefix(instructions, "<identity>"))
			require.True(t, strings.HasSuffix(instructions, "You are an AI agent.\nKeep channel rules."))
		})
	}
}

func TestResponsesProviderBuildRequest_CodexDisguiseBodyIsReplayable(t *testing.T) {
	codexVersion := upstreamreq.GetDisguiseVersionsSnapshot().EffectiveCodex
	body := `{"model":"gpt-5","input":"你好","stream":true,"prompt_cache_key":"old-key","prompt_cache_retention":"24h"}`
	for _, disguise := range []bool{false, true} {
		name := "关闭伪装"
		if disguise {
			name = "开启伪装"
		}
		t.Run(name, func(t *testing.T) {
			headers := http.Header{}
			headers.Set("User-Agent", "codex_cli_rs/0.133.0 old-client")
			headers.Set("version", "0.133.0")
			headers.Set("session_id", "session-test")
			identityMode := config.ClientIdentityAPI
			if disguise {
				identityMode = config.ClientIdentityCodex
			}
			outcome, err := (&ResponsesProvider{}).BuildRequest(RequestInput{
				Ctx:    context.Background(),
				Header: headers,
				Body:   []byte(body),
			}, &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: "responses", ClientIdentityMode: identityMode}, UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{"gpt-5": {"mapped-model"}}}, UpstreamReasoning: config.UpstreamReasoning{DisablePromptCacheKey: true}}, "sk-test")
			require.NoError(t, err)
			finalBody := assertRequestBodyReplay(t, outcome.Request)
			require.Equal(t, "mapped-model", gjson.GetBytes(finalBody, "model").String())
			require.False(t, gjson.GetBytes(finalBody, "prompt_cache_key").Exists())
			require.False(t, gjson.GetBytes(finalBody, "prompt_cache_retention").Exists())
			if disguise {
				require.Equal(t, "session-test", outcome.Request.Header.Get("session_id"))
				require.True(t, strings.HasPrefix(outcome.Request.Header.Get("User-Agent"), "codex_cli_rs/"+codexVersion+" "))
				require.Equal(t, codexVersion, outcome.Request.Header.Get("version"))
			} else {
				require.Equal(t, "api-proxy", outcome.Request.Header.Get("User-Agent"))
				require.Empty(t, outcome.Request.Header.Get("version"))
				require.Empty(t, outcome.Request.Header.Get("session_id"))
			}
			require.Equal(t, "0.133.0", headers.Get("version"), "不能修改客户端请求头")
		})
	}
}

// TestBuildUpstreamRequestRejectsNilProvider：防御性输入。
func TestBuildUpstreamRequestRejectsNilProvider(t *testing.T) {
	if _, err := BuildUpstreamRequest(nil, RequestInput{}, &config.UpstreamConfig{}, "k"); err == nil {
		t.Fatal("nil provider 应返回显式错误")
	}
}

// 已知归属可复用链；换 Key 恢复完整历史；未知归属且没有历史时必须显式拒绝。
func TestNativeResponseHistoryCredentialOwnership(t *testing.T) {
	manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "responses.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	sess, err := manager.GetOrCreateSessionForConversation(context.Background(), "", "conv-owner")
	require.NoError(t, err)
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://example.com/", ServiceType: "responses"}}
	owner := upstream.RequestIdentity("first-key").Fingerprint()
	require.NoError(t, commitFixtureTurn(manager, sess, []types.ResponsesItem{
		{Type: "text", Content: "第一轮问题"},
		{Type: "message", Role: "assistant", Content: "第一轮回答"},
	}, 10, false, "resp-owned", owner))
	body := []byte(`{"model":"m","previous_response_id":"resp-owned","input":"第二轮问题"}`)

	// 末尾斜杠规范化必须与发送端一致，否则同一 Key 会被误判为换凭据。
	upstream.BaseURL = "https://example.com"
	kept, err := PrepareNativeResponseHistory(context.Background(), manager, "conv-owner", body, upstream.RequestIdentity("first-key").Fingerprint(), nil)
	require.NoError(t, err)
	require.JSONEq(t, string(body), string(kept))

	restored, err := PrepareNativeResponseHistory(context.Background(), manager, "conv-owner", body, upstream.RequestIdentity("second-key").Fingerprint(), nil)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(restored, "previous_response_id").Exists())
	require.Len(t, gjson.GetBytes(restored, "input").Array(), 3)
	require.Equal(t, "message", gjson.GetBytes(restored, "input.0.type").String())
	require.Equal(t, "user", gjson.GetBytes(restored, "input.0.role").String())
	require.Contains(t, string(restored), "第一轮回答")

	_, err = PrepareNativeResponseHistory(context.Background(), manager, "", []byte(`{"previous_response_id":"unknown-id","input":"后缀"}`), owner, nil)
	var historyErr interface{ ClientRequestError() bool }
	require.ErrorAs(t, err, &historyErr)
	require.True(t, historyErr.ClientRequestError())

	// 生产请求带有 conversation ID；不存在的历史必须保持客户端错误分类。
	_, err = PrepareNativeResponseHistory(context.Background(), manager, "conv-owner", []byte(`{"previous_response_id":"missing-id","input":"后缀"}`), owner, nil)
	var clientErr interface{ ClientRequestError() bool }
	require.ErrorAs(t, err, &clientErr)
	require.True(t, clientErr.ClientRequestError())

	require.NoError(t, commitFixtureTurn(manager, sess, []types.ResponsesItem{
		{Type: "text", Content: "第二轮问题"},
		{Type: "message", Role: "assistant", Content: "第二轮回答"},
	}, 10, false, "resp-newer", owner))
	// 同 Key、换 Key及跨协议都恢复指定响应，不把后来产生的回答带进旧分支。
	provider := &ResponsesProvider{SessionManager: manager}
	for _, protocol := range []string{"responses", "openai"} {
		upstream.ServiceType = protocol
		for _, key := range []string{"first-key", "second-key"} {
			outcome, err := provider.BuildRequest(RequestInput{Ctx: context.Background(), Body: body, ConversationID: "conv-owner"}, upstream, key)
			require.NoError(t, err)
			encoded, err := io.ReadAll(outcome.Request.Body)
			require.NoError(t, err)
			require.NoError(t, outcome.Request.Body.Close())
			require.NotContains(t, string(encoded), "第二轮回答")
		}
		fullHistory := []byte(`{"model":"m","previous_response_id":"resp-owned","input":[{"role":"user","content":[{"type":"input_text","text":"第一轮问题"}]},{"role":"assistant","content":[{"type":"output_text","text":"第一轮回答"}]},{"role":"user","content":[{"type":"input_text","text":"新的分支"}]}]}`)
		outcome, err := provider.BuildRequest(RequestInput{Ctx: context.Background(), Body: fullHistory, ConversationID: "conv-owner"}, upstream, "second-key")
		require.NoError(t, err)
		encoded, err := io.ReadAll(outcome.Request.Body)
		require.NoError(t, err)
		require.NoError(t, outcome.Request.Body.Close())
		require.Contains(t, string(encoded), "新的分支")
		require.NotContains(t, string(encoded), "第二轮回答")

	}
}
