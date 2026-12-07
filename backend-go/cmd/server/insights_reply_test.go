package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/storage/logger"
)

func TestInsightsLogSource_ReadsActualSynthesizedReply(t *testing.T) {
	for _, test := range []struct {
		name, protocol, event, want string
	}{
		{"messages_text", "claude", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"修改已完成"}}`, "修改已完成"},
		{"responses_json_text", "responses", `{"type":"response.output_text.delta","output_index":0,"delta":"{\"result\":\"完成\"}"}`, `{"result":"完成"}`},
		{"text_looks_like_response", "responses", `{"type":"response.output_text.delta","output_index":0,"delta":"{\"content\":\"这是回复原文\"}"}`, `{"content":"这是回复原文"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, logs.Close()) })
			synth := codec.NewStreamSynthesizer(test.protocol, 16384)
			synth.ProcessLine("data: " + test.event)
			require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: "r", Phase: logger.PhaseStreamSynth, Body: synth.GetSynthesizedContent()}))
			require.NoError(t, logs.Flush())
			text, err := (insightsLogSource{logs: logs}).ReadReply(context.Background(), "r")
			require.NoError(t, err)
			require.Equal(t, test.want, text)
		})
	}
}

func TestInsightsLogSource_PrefersStructuredUpstreamOverReadableSynthesis(t *testing.T) {
	logs, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, logs.Close()) })
	for _, entry := range []logger.TrafficLog{
		{RequestID: "r", Phase: logger.PhaseUpstreamResponse, StatusCode: 200, Body: `{"content":[{"type":"thinking","thinking":"推理"},{"type":"text","text":"完成"},{"type":"tool_use","name":"read","input":{"secret":"工具参数"}}]}`},
		{RequestID: "r", Phase: logger.PhaseStreamSynth, Body: "完成\nTool Call: read({\"secret\":\"工具参数\"}) [ID: t1]"},
	} {
		require.NoError(t, logs.RecordTraffic(entry))
	}
	require.NoError(t, logs.Flush())
	text, err := (insightsLogSource{logs: logs}).ReadReply(context.Background(), "r")
	require.NoError(t, err)
	require.Equal(t, "完成", text)
	require.NotContains(t, text, "工具参数")
}

func TestInsightsLogSource_ReadsUpstreamSSEAcrossEntryProtocols(t *testing.T) {
	for _, test := range []struct {
		protocol, body string
	}{
		{"claude", `{"id":"m1","type":"message","role":"assistant","model":"claude","content":[{"type":"thinking","thinking":"推理"},{"type":"text","text":"完成"},{"type":"tool_use","id":"t1","name":"read","input":{"secret":"工具参数"}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`},
		{"responses", `{"id":"r1","object":"response","model":"gpt","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"完成","annotations":[]}]}]}`},
		{"openai", `{"id":"c1","object":"chat.completion","model":"gpt","choices":[{"index":0,"message":{"role":"assistant","content":"完成","reasoning_content":"推理","tool_calls":[{"id":"t1","type":"function","function":{"name":"read","arguments":"{\"secret\":\"工具参数\"}"}}]},"finish_reason":"tool_calls"}]}`},
		{"gemini", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"thought":true,"text":"推理"},{"text":"完成"},{"functionCall":{"name":"read","args":{"secret":"工具参数"}}}]},"finishReason":"STOP"}]}`},
	} {
		t.Run(test.protocol, func(t *testing.T) {
			stream, err := converters.ResponseJSONToSSE(test.protocol, []byte(test.body))
			require.NoError(t, err)
			logs, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, logs.Close()) })
			// 入口协议不代表上游协议，Messages 请求可以路由到任意上游。
			require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: "r", APIType: "messages", Phase: logger.PhaseUpstreamResponse, Stream: true, StatusCode: 200, Body: string(stream)}))
			require.NoError(t, logs.Flush())
			text, err := (insightsLogSource{logs: logs}).ReadReply(context.Background(), "r")
			require.NoError(t, err)
			require.Equal(t, "完成", text)
		})
	}
}

func TestInsightsLogSource_HandlesLegacyToolsTruncationAndCorruption(t *testing.T) {
	for _, test := range []struct {
		name, phase, body, want string
		truncated, wantError    bool
	}{
		{"legacy_colon_text", logger.PhaseStreamSynth, ":) 完成", ":) 完成", false, false},
		{"legacy_event_text", logger.PhaseStreamSynth, "event: 这是正文", "event: 这是正文", false, false},
		{"legacy_tools", logger.PhaseStreamSynth, "完成\nTool Call: read({\"secret\":\"工具参数\"}) [ID: t1]", "完成", false, false},
		{"legacy_tools_only", logger.PhaseStreamSynth, "\nTool Call: read({\"secret\":\"工具参数\"}) [ID: t1]", "", false, false},
		{"truncated_synthesis", logger.PhaseStreamSynth, "回复的开头", "", true, false},
		{"truncated_sse", logger.PhaseUpstreamResponse, "data: {\"choices\":[", "", true, false},
		{"corrupt_json", logger.PhaseUpstreamResponse, "损坏的响应", "", false, true},
		{"corrupt_sse", logger.PhaseUpstreamResponse, "data: {broken}\n\n", "", false, true},
		{"missing_terminal", logger.PhaseUpstreamResponse, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"未完成\"}}]}\n\n", "", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, logs.Close()) })
			require.NoError(t, logs.RecordTraffic(logger.TrafficLog{RequestID: "r", Phase: test.phase, StatusCode: 200, Body: test.body, Truncated: test.truncated}))
			require.NoError(t, logs.Flush())
			text, err := (insightsLogSource{logs: logs}).ReadReply(context.Background(), "r")
			if test.wantError {
				require.Error(t, err)
				require.Contains(t, err.Error(), "请求 r")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, test.want, text)
		})
	}
}
