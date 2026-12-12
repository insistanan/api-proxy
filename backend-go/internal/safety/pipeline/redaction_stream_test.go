package pipeline

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestRestoreAttachedSSEEventInvalidBinding(t *testing.T) {
	c := &RequestBinding{Ctx: t.Context()}
	c.Set(contentSafetyPipelineKey, &attachedHookPipeline{})
	for _, tc := range []struct{ event, want string }{
		{": heartbeat\n\n", ": heartbeat\n\n"},
		{"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", ""},
	} {
		got, err := RestoreAttachedSSEEvent(c, tc.event)
		require.Error(t, err)
		require.Equal(t, tc.want, got)
	}
}

func TestToolDelivery_LargeOutputWaitsForReviewAndPreservesOrder(t *testing.T) {
	for _, limit := range []string{"bytes", "events"} {
		t.Run(limit, func(t *testing.T) {
			c := &RequestBinding{Ctx: t.Context()}
			settings := config.DefaultContentSafetyConfig()
			settings.Enabled = true
			settings.SensitiveData.Mode = config.ContentSafetyModeMask
			settings.SensitiveInfo.Enabled = true
			tool := &streamToolArgumentState{name: "lookup", scanned: true}
			attached := &attachedHookPipeline{
				pipeline: NewPipeline(), stream: sensitive.NewStreamCmdScanner(nil),
				streamSettings: settings, streamMaskMode: config.ContentSafetyModeMask,
				toolArgs: map[string]*streamToolArgumentState{"messages.content_block.0": tool},
			}
			c.Set(contentSafetyPipelineKey, attached)
			if limit == "bytes" {
				attached.toolDelivery = []string{":" + strings.Repeat("x", (4<<20)+1) + "\n\n"}
			} else {
				attached.toolDelivery = make([]string, 8192)
				for index := range attached.toolDelivery {
					attached.toolDelivery[index] = ": pending\n\n"
				}
			}
			buffered := strings.Join(attached.toolDelivery, "")
			sent, err := RestoreAttachedSSEEvent(c, ": heartbeat\n\n")
			require.Empty(t, sent, "仍待结束确认的工具不能提前交付")
			require.NoError(t, err, "合法内容不能因超过旧容量阈值而失败")
			buffered += ": heartbeat\n\n"
			require.Equal(t, buffered, strings.Join(attached.toolDelivery, ""))
			const stop = "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"
			sent, err = RestoreAttachedSSEEvent(c, stop)
			require.NoError(t, err)
			require.Equal(t, buffered+stop, sent)
			require.Empty(t, attached.toolDelivery)
		})
	}
}

func TestRestoreAttachedSSEEventAcrossChunksAndFlushesIncompletePrefix(t *testing.T) {
	c := &RequestBinding{Ctx: t.Context()}
	attached := &attachedHookPipeline{pipeline: NewPipeline(), vault: sensitive.NewVault(), stream: sensitive.NewStreamCmdScanner(nil)}
	c.Set(contentSafetyPipelineKey, attached)
	original := "18012345523"
	placeholder, err := attached.vault.Mask(original, []sensitive.RedactionMatch{{
		Type: "PHONE", Rule: "phone", Original: original, Start: 0, End: len(original),
	}})
	require.NoError(t, err, "创建占位符失败: %v", err)

	for split := 0; split <= len(placeholder); split++ {
		attached.restorers = nil
		attached.restorePending = nil
		first, restoreErr := RestoreAttachedSSEEvent(c, sseTextEvent(t, placeholder[:split]))
		require.NoError(t, restoreErr, "split=%d 处理首段失败: %v", split, restoreErr)
		second, restoreErr := RestoreAttachedSSEEvent(c, sseTextEvent(t, placeholder[split:]+" ok"))
		require.NoError(t, restoreErr, "split=%d 处理末段失败: %v", split, restoreErr)
		if got := sseDeltaText(t, first) + sseDeltaText(t, second); got != original+" ok" {
			t.Fatalf("split=%d 跨事件还原结果 = %q", split, got)
		}
	}

	attached.restorers = nil
	attached.restorePending = nil
	exact, err := RestoreAttachedSSEEvent(c, sseTextEvent(t, placeholder))
	require.NoError(t, err, "处理完整占位符事件失败: %v", err)
	if got := sseDeltaText(t, exact); got != "" {
		t.Fatalf("尚未确认右边界时不应提前还原: %q", got)
	}
	terminal, err := RestoreAttachedSSEEvent(c, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	require.NoError(t, err, "处理完整占位符后的终止事件失败: %v", err)
	require.False(t, !strings.Contains(terminal, original) || strings.Index(terminal, original) > strings.Index(terminal, "message_stop"), "完整占位符必须在终止事件前还原: %q", terminal)

	attached.restorers = nil
	attached.restorePending = nil
	split := len(placeholder) / 2
	incomplete := placeholder[:split]
	event, err := RestoreAttachedSSEEvent(c, sseTextEvent(t, incomplete))
	require.NoError(t, err, "处理未完成占位符失败: %v", err)
	if got := sseDeltaText(t, event); got != "" {
		t.Fatalf("未完成前缀不应提前输出: %q", got)
	}
	terminal, err = RestoreAttachedSSEEvent(c, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	require.NoError(t, err, "处理终止事件失败: %v", err)
	require.False(t, !strings.Contains(terminal, incomplete) || strings.Index(terminal, incomplete) > strings.Index(terminal, "message_stop"), "残片必须在终止事件前释放: %q", terminal)
}

func TestRestoreAttachedSSEEventIsolatesParallelToolCallStreams(t *testing.T) {
	c := &RequestBinding{Ctx: t.Context()}
	attached := &attachedHookPipeline{pipeline: NewPipeline(), vault: sensitive.NewVault(), stream: sensitive.NewStreamCmdScanner(nil)}
	c.Set(contentSafetyPipelineKey, attached)

	firstOriginal := "first-secret-value"
	secondOriginal := "second-secret-value"
	firstPlaceholder := maskTestValue(t, attached.vault, "SECRET", firstOriginal)
	secondPlaceholder := maskTestValue(t, attached.vault, "SECRET", secondOriginal)
	firstSplit := len(firstPlaceholder) / 2
	secondSplit := len(secondPlaceholder) / 2

	firstHead, err := RestoreAttachedSSEEvent(c, sseToolArgumentEvent(t, 0, firstPlaceholder[:firstSplit]))
	require.NoError(t, err, "处理第一个工具流首段失败: %v", err)
	secondHead, err := RestoreAttachedSSEEvent(c, sseToolArgumentEvent(t, 1, secondPlaceholder[:secondSplit]))
	require.NoError(t, err, "处理第二个工具流首段失败: %v", err)
	firstTail, err := RestoreAttachedSSEEvent(c, sseToolArgumentEvent(t, 0, firstPlaceholder[firstSplit:]+" "))
	require.NoError(t, err, "处理第一个工具流末段失败: %v", err)
	secondTail, err := RestoreAttachedSSEEvent(c, sseToolArgumentEvent(t, 1, secondPlaceholder[secondSplit:]+" "))
	require.NoError(t, err, "处理第二个工具流末段失败: %v", err)

	if got := sseToolArguments(t, firstHead) + sseToolArguments(t, firstTail); got != firstOriginal+" " {
		t.Fatalf("第一个工具流还原结果 = %q", got)
	}
	if got := sseToolArguments(t, secondHead) + sseToolArguments(t, secondTail); got != secondOriginal+" " {
		t.Fatalf("第二个工具流还原结果 = %q", got)
	}
	for _, original := range []string{`C:\Users\name\file.txt`, "包含\"引号\"\n和换行"} {
		placeholder := maskTestValue(t, attached.vault, "SECRET", original)
		arguments := `{"command":"` + placeholder + `"}`
		for split := 0; split <= len(arguments); split++ {
			attached.restorers = nil
			attached.restorePending = nil
			first, err := RestoreAttachedSSEEvent(c, sseToolArgumentEvent(t, 2, arguments[:split]))
			require.NoError(t, err)
			second, err := RestoreAttachedSSEEvent(c, sseToolArgumentEvent(t, 2, arguments[split:]))
			require.NoError(t, err)
			var decoded map[string]string
			require.NoError(t, json.Unmarshal([]byte(sseToolArguments(t, first)+sseToolArguments(t, second)), &decoded), "还原后的工具参数必须保持合法 JSON")
			require.False(t, decoded["command"] != original, "工具参数转义改变了执行内容: got=%q want=%q", decoded["command"], original)
		}
	}
}

func TestResetAttachedStreamRestorationKeepsVaultAndDropsAttemptFragments(t *testing.T) {
	c := &RequestBinding{Ctx: t.Context()}
	attached := &attachedHookPipeline{pipeline: NewPipeline(), vault: sensitive.NewVault(), stream: sensitive.NewStreamCmdScanner(nil)}
	c.Set(contentSafetyPipelineKey, attached)
	original := "retry-secret-value"
	placeholder := maskTestValue(t, attached.vault, "SECRET", original)
	split := len(placeholder) / 2

	firstAttempt, err := RestoreAttachedSSEEvent(c, sseTextEvent(t, placeholder[:split]))
	require.NoError(t, err, "处理首次尝试分片失败: %v", err)
	if got := sseDeltaText(t, firstAttempt); got != "" {
		t.Fatalf("首次尝试的未完成前缀不应输出: %q", got)
	}
	attached.toolDelivery = []string{"data: stale-tool-event\n\n"}
	attached.toolArgs = map[string]*streamToolArgumentState{"old-tool": {name: "Bash"}}
	require.NoError(t, ResetAttachedStreamRestoration(c), "重置流式还原状态失败")
	require.False(t, len(attached.toolDelivery) != 0 || len(attached.toolArgs) != 0, "重试必须清除上一轮未交付的工具事件和审核状态")

	retry, err := RestoreAttachedSSEEvent(c, sseTextEvent(t, placeholder+" "))
	require.NoError(t, err, "处理重试事件失败: %v", err)
	if got := sseDeltaText(t, retry); got != original+" " {
		t.Fatalf("重试应复用 Vault 且不拼接旧分片: %q", got)
	}
}

func TestRestoreAttachedResponseBodyRestoresJSONAndPlainErrorBodies(t *testing.T) {
	c := &RequestBinding{Ctx: t.Context()}
	attached := &attachedHookPipeline{pipeline: NewPipeline(), vault: sensitive.NewVault(), stream: sensitive.NewStreamCmdScanner(nil)}
	c.Set(contentSafetyPipelineKey, attached)
	original := "upstream-secret-value"
	placeholder := maskTestValue(t, attached.vault, "SECRET", original)

	jsonBody, err := RestoreAttachedResponseBody(c, []byte(`{"error":{"message":"`+placeholder+`"}}`))
	require.NoError(t, err, "还原 JSON 错误体失败: %v", err)
	require.False(t, strings.Contains(string(jsonBody), placeholder) || !strings.Contains(string(jsonBody), original), "JSON 错误体未精确还原: %s", jsonBody)

	plainBody, err := RestoreAttachedResponseBody(c, []byte("upstream error: "+placeholder))
	require.NoError(t, err, "还原纯文本错误体失败: %v", err)
	if got := string(plainBody); got != "upstream error: "+original {
		t.Fatalf("纯文本错误体还原结果 = %q", got)
	}
	for _, original := range []string{`C:\Users\name\file.txt`, "包含\"引号\"\n和换行"} {
		placeholder := maskTestValue(t, attached.vault, "SECRET", original)
		body := []byte(`{"output":[{"type":"function_call","name":"Bash","arguments":"{\"command\":\"` + placeholder + `\"}"}]}`)
		restored, err := RestoreAttachedResponseBody(c, body)
		require.NoError(t, err)
		var response struct {
			Output []struct {
				Arguments string `json:"arguments"`
			} `json:"output"`
		}
		require.NoError(t, json.Unmarshal(restored, &response))
		var arguments map[string]string
		require.NoError(t, json.Unmarshal([]byte(response.Output[0].Arguments), &arguments), "非流式工具参数还原后必须保持合法 JSON")
		require.False(t, arguments["command"] != original, "非流式工具参数含义被改变: got=%q want=%q", arguments["command"], original)
		encodedOriginal, err := json.Marshal(original)
		require.NoError(t, err)
		for _, payload := range []string{
			`{"type":"content_block_start","content_block":{"type":"tool_use","input":{"command":"` + placeholder + `"}}}`,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"Bash","args":{"command":"` + placeholder + `"}}}]}}]}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"custom_tool_call","name":"shell","input":"` + placeholder + `"}}`,
		} {
			event, err := RestoreAttachedSSEEvent(c, "data: "+payload+"\n\n")
			require.NoError(t, err)
			require.False(t, strings.Contains(event, placeholder) || !strings.Contains(event, string(encodedOriginal)), "工具完整快照必须立即还原末尾占位符: %s", event)
		}
	}
}

func sseTextEvent(t *testing.T, text string) string {
	t.Helper()
	body, err := codec.MarshalJSONNoEscape(map[string]interface{}{
		"type":  "content_block_delta",
		"delta": map[string]interface{}{"type": "text_delta", "text": text},
	})
	require.NoError(t, err, "序列化 SSE 测试事件失败: %v", err)
	return "event: content_block_delta\ndata: " + string(body) + "\n\n"
}

func sseToolArgumentEvent(t *testing.T, index int, arguments string) string {
	t.Helper()
	body, err := codec.MarshalJSONNoEscape(map[string]interface{}{
		"choices": []interface{}{
			map[string]interface{}{
				"index": 0,
				"delta": map[string]interface{}{
					"tool_calls": []interface{}{
						map[string]interface{}{
							"index":    index,
							"function": map[string]interface{}{"arguments": arguments},
						},
					},
				},
			},
		},
	})
	require.NoError(t, err, "序列化工具参数 SSE 测试事件失败: %v", err)
	return "data: " + string(body) + "\n\n"
}

func sseToolArguments(t *testing.T, event string) string {
	t.Helper()
	for _, line := range strings.Split(event, "\n") {
		payload, ok := codec.SSEDataJSON(line)
		if !ok {
			continue
		}
		var value map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(payload), &value), "解析工具参数 SSE 测试事件失败")
		choices := value["choices"].([]interface{})
		choice := choices[0].(map[string]interface{})
		delta := choice["delta"].(map[string]interface{})
		toolCalls := delta["tool_calls"].([]interface{})
		toolCall := toolCalls[0].(map[string]interface{})
		function := toolCall["function"].(map[string]interface{})
		return function["arguments"].(string)
	}
	return ""
}

func maskTestValue(t *testing.T, vault *sensitive.Vault, kind, original string) string {
	t.Helper()
	placeholder, err := vault.Mask(original, []sensitive.RedactionMatch{{
		Type: kind, Rule: "test", Original: original, Start: 0, End: len(original),
	}})
	require.NoError(t, err, "创建测试占位符失败: %v", err)
	return placeholder
}

func sseDeltaText(t *testing.T, event string) string {
	t.Helper()
	for _, line := range strings.Split(event, "\n") {
		payload, ok := codec.SSEDataJSON(line)
		if !ok {
			continue
		}
		var value map[string]interface{}
		require.NoError(t, json.Unmarshal([]byte(payload), &value), "解析 SSE 测试事件失败")
		delta, _ := value["delta"].(map[string]interface{})
		text, _ := delta["text"].(string)
		return text
	}
	return ""
}

func TestStreamTerminalEventUsesProtocolFields(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		event    string
		terminal bool
	}{
		{name: "正文中的结束字样", event: `data: {"type":"content_block_delta","delta":{"text":"示例 [DONE]"}}`},
		{name: "结构中的普通字符串", event: `data: {"text":"message_stop","finish_reason":null}`},
		{name: "Messages 结束", event: "data: {\"type\":\t\"message_stop\"}\n\n", terminal: true},
		{name: "Responses 结束", event: "data:{\"type\":\t\"response.completed\"}\n\n", terminal: true},
		{name: "Chat 单候选结束不是整流结束", event: `data: {"choices":[{"finish_reason":"tool_calls"}]}`},
		{name: "Gemini 单候选结束不是整流结束", event: `data: {"candidates":[{"finishReason":"STOP"}]}`},
		{name: "精确结束标记", event: "data:[DONE]\n\n", terminal: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			parsed, err := parseSafetyEvent(testCase.event, nil)
			require.NoError(t, err)
			if got := parsed.boundary.terminal; got != testCase.terminal {
				t.Fatalf("终止判断=%v，期望=%v", got, testCase.terminal)
			}
		})
	}
}

func TestRestorationKeepsLogicalChoiceWhenArrayPositionChanges(t *testing.T) {
	vault := sensitive.NewVault()
	placeholder := maskTestValue(t, vault, "TEST", "original-value")
	c := &RequestBinding{Ctx: t.Context()}
	attached := &attachedHookPipeline{pipeline: NewPipeline(), vault: vault, stream: sensitive.NewStreamCmdScanner(nil)}
	c.Set(contentSafetyPipelineKey, attached)
	defer ClearAttachedSensitiveData(c)
	split := len(placeholder) / 2
	first, err := json.Marshal(map[string]any{
		"choices": []any{
			map[string]any{"index": 0, "delta": map[string]any{"content": "other"}},
			map[string]any{"index": 1, "delta": map[string]any{"content": placeholder[:split]}},
		},
	})
	require.NoError(t, err)
	if _, err := RestoreAttachedSSEEvent(c, "data: "+string(first)+"\n\n"); err != nil {
		t.Fatal(err)
	}
	// index=1 在此块位于数组位置 0，必须继续前一块的还原状态。
	second, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"index": 1, "delta": map[string]any{"content": placeholder[split:] + " "}}},
	})
	require.NoError(t, err)
	output, err := RestoreAttachedSSEEvent(c, "data: "+string(second)+"\n\n")
	require.False(t, err != nil || !strings.Contains(output, "original-value"), "候选位置变化后应完整还原: %s, %v", output, err)
	require.False(t, len(attached.restorePending) != 0, "完整还原后不应遗留旧数组位置的暂存状态")
}

func TestInspectSSEUsesFinalWireAndPreservesNumbers(t *testing.T) {
	c := &RequestBinding{Ctx: t.Context()}
	v := sensitive.NewVault()
	placeholder := maskTestValue(t, v, "CUSTOM", "fixture-value")
	event := "event: output\ndata: {\"index\":9007199254740993,\"text\":\"" + placeholder + "!\"}\n\n"
	c.Set(contentSafetyPipelineKey, &attachedHookPipeline{pipeline: NewPipeline(), vault: v})
	calls := 0
	got, err := InspectAttachedSSEEvent(c, event, func(index int, data map[string]any) error {
		calls++
		require.Equal(t, 1, index)
		require.Equal(t, json.Number("9007199254740993"), data["index"])
		require.Equal(t, placeholder+"!", data["text"])
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Contains(t, got, "9007199254740993")
	require.Contains(t, got, "fixture-value!")
	require.NotContains(t, got, placeholder)
}
