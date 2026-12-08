package upstreamreq

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var antigravityBenchmarkBody []byte
var antigravityBenchmarkText string

// 历史含大量工具结果，避免只测单个大字符串而低估逐字段解码与分配。
func BenchmarkAntigravityBodyDisguise(b *testing.B) {
	for _, format := range []string{BodyFormatMessages, BodyFormatResponses, BodyFormatChat, BodyFormatGemini} {
		b.Run(format, func(b *testing.B) {
			payload := map[string]interface{}{"model": "benchmark-model", "seed": json.Number("9007199254740993")}
			system := "You are Codex, an agent based on GPT-6.\n" + strings.Repeat("Follow the user's instructions. 保留用户指令。\n", 1024)
			var history []interface{}
			for i := 0; i < 512; i++ {
				history = append(history, map[string]interface{}{
					"role": "user", "content": strings.Repeat("tool result <code> & data; ", 80),
					"metadata": map[string]interface{}{"index": i, "enabled": true},
				})
			}
			switch format {
			case BodyFormatMessages:
				payload["system"], payload["messages"] = system, history
			case BodyFormatResponses:
				payload["instructions"], payload["input"] = system, history
			case BodyFormatChat:
				payload["messages"] = append([]interface{}{map[string]interface{}{"role": "system", "content": system}}, history...)
			case BodyFormatGemini:
				payload["systemInstruction"] = map[string]interface{}{"parts": []interface{}{map[string]interface{}{"text": system}}}
				payload["contents"] = history
			}
			body, err := json.Marshal(payload)
			if err != nil {
				b.Fatal(err)
			}
			verifyAntigravityBody(b, body, format)
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for b.Loop() {
				antigravityBenchmarkBody = ApplyAntigravityBodyDisguise(body, format)
			}
		})
	}
}

// 对照完整解码路径，确认只展开系统字段仍保持历史、数字精度与身份清洗语义。
func verifyAntigravityBody(b *testing.B, body []byte, format string) {
	b.Helper()
	decoded, err := decodeIdentityJSON(body)
	if err != nil {
		b.Fatal(err)
	}
	payload := decoded.(map[string]interface{})
	var sanitize func(map[string]interface{}) bool
	var prepend func(map[string]interface{})
	switch format {
	case BodyFormatMessages:
		sanitize, prepend = sanitizeMessagesSystem, prependMessagesIdentity
	case BodyFormatResponses:
		sanitize, prepend = sanitizeResponsesInstructions, prependResponsesIdentity
	case BodyFormatChat:
		sanitize, prepend = sanitizeChatSystemMessages, prependChatIdentity
	case BodyFormatGemini:
		sanitize, prepend = sanitizeGeminiSystemInstruction, prependGeminiIdentity
	default:
		b.Fatal("未知基准格式")
	}
	if !sanitize(payload) {
		prepend(payload)
	}
	actual, err := decodeIdentityJSON(ApplyAntigravityBodyDisguise(body, format))
	if err != nil || !reflect.DeepEqual(actual, payload) {
		b.Fatalf("身份清洗与完整解码路径语义不一致: %v", err)
	}
}

func BenchmarkAntigravitySystemText(b *testing.B) {
	for _, opener := range []string{"Follow the user.\n", "You are Codex, an agent based on GPT-6.\n"} {
		b.Run(strings.Fields(opener)[0], func(b *testing.B) {
			text := opener + strings.Repeat("Keep user instructions. 保留用户指令。\n", 4096)
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			b.ResetTimer()
			for b.Loop() {
				antigravityBenchmarkText, _ = sanitizeAntigravitySystemText(text)
			}
		})
	}
}
