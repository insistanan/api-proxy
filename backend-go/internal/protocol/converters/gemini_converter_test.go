package converters

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/converters/togemini"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestClaudeResponseToGemini_WithThoughtSignature(t *testing.T) {
	for _, tc := range []struct {
		name, signature string
		present         bool
	}{
		{"不把 Claude signature 当作 Gemini 签名", "original_signature_from_claude", true},
		{"缺少签名时不生成占位签名", "", false},
		{"空签名不转换为占位签名", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := map[string]interface{}{"type": "tool_use", "name": "test_function", "input": map[string]interface{}{"arg": "value"}}
			if tc.present {
				tool["signature"] = tc.signature
			}
			response, err := togemini.ClaudeResponse(map[string]interface{}{"stop_reason": "tool_use", "content": []interface{}{tool}})
			require.NoError(t, err)
			require.NotNil(t, response)
			require.Len(t, response.Candidates, 1)
			require.NotNil(t, response.Candidates[0].Content)
			require.Len(t, response.Candidates[0].Content.Parts, 1)
			call := response.Candidates[0].Content.Parts[0].FunctionCall
			require.NotNil(t, call)
			require.Empty(t, call.ThoughtSignature)
			require.Equal(t, "test_function", call.Name)
			require.Equal(t, map[string]interface{}{"arg": "value"}, call.Args)
		})
	}
}

func TestOpenAIResponseToGemini_WithThoughtSignature(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls [][2]string
	}{
		{"Chat 转 Gemini 不生成签名", [][2]string{{"test_function", `{"arg":"value"}`}}},
		{"多个工具调用保持顺序且均不生成签名", [][2]string{{"function1", `{"arg1":"value1"}`}, {"function2", `{"arg2":"value2"}`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make([]interface{}, len(tc.calls))
			for i, call := range tc.calls {
				calls[i] = map[string]interface{}{"function": map[string]interface{}{"name": call[0], "arguments": call[1]}}
			}
			response, err := togemini.ChatResponse(map[string]interface{}{"choices": []interface{}{map[string]interface{}{
				"finish_reason": "tool_calls", "message": map[string]interface{}{"tool_calls": calls},
			}}})
			require.NoError(t, err)
			require.NotNil(t, response)
			require.Len(t, response.Candidates, 1)
			require.NotNil(t, response.Candidates[0].Content)
			require.Len(t, response.Candidates[0].Content.Parts, len(tc.calls))
			for i, part := range response.Candidates[0].Content.Parts {
				require.NotNil(t, part.FunctionCall)
				require.Empty(t, part.FunctionCall.ThoughtSignature)
				require.Equal(t, tc.calls[i][0], part.FunctionCall.Name)
			}
		})
	}
}

func TestGeminiThinkingHistory_DroppedAcrossProtocols(t *testing.T) {
	input := &types.GeminiRequest{GenerationConfig: &types.GeminiGenerationConfig{MaxOutputTokens: 4096}, Contents: []types.GeminiContent{
		{Role: "model", Parts: []types.GeminiPart{{Thought: true, Text: "private-thought", ThoughtSignature: "gemini-signature"}}},
		{Role: "model", Parts: []types.GeminiPart{
			{Thought: true, Text: "private-thought", ThoughtSignature: "gemini-signature"},
			{Text: "visible-answer"},
			{FunctionCall: &types.GeminiFunctionCall{Name: "tool", Args: map[string]interface{}{"key": "value"}, ThoughtSignature: "gemini-signature"}},
		}},
	}}
	before, err := json.Marshal(input)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, target string
	}{
		{"Claude", "claude"},
		{"Chat", "openai"},
		{"Responses", "responses"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converted, err := ConvertGeminiRequestToUpstream(input, "model", tc.target, nil)
			require.NoError(t, err)
			actual, err := json.Marshal(converted)
			require.NoError(t, err)
			require.NotContains(t, string(actual), "private-thought")
			require.NotContains(t, string(actual), "gemini-signature")
			require.Contains(t, string(actual), "visible-answer")
			require.Contains(t, string(actual), `"name":"tool"`)
			if tc.name == "Responses" {
				require.Len(t, converted["input"], 2, "Responses 应输出一条助手消息加一条 function_call")
			} else {
				require.Len(t, converted["messages"], 1, "不能因删除纯思考部分而发送空助手消息")
			}
			after, err := json.Marshal(input)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestGeminiToResponsesRequestAndResponse(t *testing.T) {
	temp := 0.5
	req := &types.GeminiRequest{
		SystemInstruction: &types.GeminiContent{Parts: []types.GeminiPart{{Text: "系统提示"}}},
		Contents: []types.GeminiContent{
			{Role: "user", Parts: []types.GeminiPart{{Text: "查天气"}}},
			{Role: "model", Parts: []types.GeminiPart{{FunctionCall: &types.GeminiFunctionCall{ID: "call_1", Name: "get_weather", Args: map[string]interface{}{"city": "Shanghai"}}}}},
			{Role: "user", Parts: []types.GeminiPart{{FunctionResponse: &types.GeminiFunctionResponse{ID: "call_1", Name: "get_weather", Response: map[string]interface{}{"temp": 22}}}}},
		},
		Tools:            []types.GeminiTool{{FunctionDeclarations: []types.GeminiFunctionDeclaration{{Name: "get_weather", Description: "查询天气"}}}},
		ToolConfig:       &types.GeminiToolConfig{FunctionCallingConfig: &types.GeminiFunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"get_weather"}}},
		GenerationConfig: &types.GeminiGenerationConfig{MaxOutputTokens: 1024, Temperature: &temp, ThinkingConfig: &types.GeminiThinkingConfig{ThinkingLevel: "high"}},
	}
	converted, err := ConvertGeminiRequestToUpstream(req, "gpt-5", "responses", nil)
	require.NoError(t, err)
	require.Equal(t, "gpt-5", converted["model"])
	require.Equal(t, "系统提示", converted["instructions"])
	require.Equal(t, 1024, converted["max_output_tokens"])
	require.Equal(t, map[string]interface{}{"effort": "high"}, converted["reasoning"])
	require.Equal(t, map[string]interface{}{"type": "function", "name": "get_weather"}, converted["tool_choice"])
	inputItems, ok := converted["input"].([]interface{})
	require.True(t, ok)
	require.Len(t, inputItems, 3)

	respJSON := []byte(`{
		"status": "completed",
		"output": [
			{"type": "reasoning", "summary": [{"type": "summary_text", "text": "先思考"}]},
			{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "上海 22 度"}]},
			{"type": "function_call", "call_id": "call_2", "name": "notify", "arguments": "{\"ok\":true}"}
		],
		"usage": {"input_tokens": 120, "output_tokens": 30, "input_tokens_details": {"cached_tokens": 40}}
	}`)
	geminiResp, err := togemini.ResponsesResponse(respJSON)
	require.NoError(t, err)
	require.Len(t, geminiResp.Candidates, 1)
	require.Equal(t, "STOP", geminiResp.Candidates[0].FinishReason)
	require.Len(t, geminiResp.Candidates[0].Content.Parts, 3)
	require.True(t, geminiResp.Candidates[0].Content.Parts[0].Thought)
	require.Equal(t, "先思考", geminiResp.Candidates[0].Content.Parts[0].Text)
	require.Equal(t, "上海 22 度", geminiResp.Candidates[0].Content.Parts[1].Text)
	require.Equal(t, "notify", geminiResp.Candidates[0].Content.Parts[2].FunctionCall.Name)
	require.Equal(t, map[string]interface{}{"ok": true}, geminiResp.Candidates[0].Content.Parts[2].FunctionCall.Args)
	require.Equal(t, 120, geminiResp.UsageMetadata.PromptTokenCount)
	require.Equal(t, 40, geminiResp.UsageMetadata.CachedContentTokenCount)
	require.Equal(t, 30, geminiResp.UsageMetadata.CandidatesTokenCount)
}
