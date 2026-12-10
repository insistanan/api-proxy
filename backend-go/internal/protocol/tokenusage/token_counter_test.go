package tokenusage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEstimateResponsesRequestTokens(t *testing.T) {
	tests := []struct {
		name        string
		request     map[string]interface{}
		minExpected int
	}{
		{
			name: "simple_string_input",
			request: map[string]interface{}{
				"model": "gpt-4",
				"input": "Hello, how are you?",
			},
			minExpected: 5,
		},
		{
			name: "with_instructions",
			request: map[string]interface{}{
				"model":        "gpt-4",
				"instructions": "You are a helpful assistant.",
				"input":        "Hello",
			},
			minExpected: 8,
		},
		{
			name: "with_array_input",
			request: map[string]interface{}{
				"model": "gpt-4",
				"input": []interface{}{
					map[string]interface{}{
						"type":    "message",
						"role":    "user",
						"content": "Hello, how are you today?",
					},
				},
			},
			minExpected: 6,
		},
		{
			name: "with_tools",
			request: map[string]interface{}{
				"model": "gpt-4",
				"input": "Use the tool",
				"tools": []interface{}{
					map[string]interface{}{"name": "search"},
					map[string]interface{}{"name": "compute"},
				},
			},
			minExpected: 300, // 2 tools * 150 = 300
		},
		{
			name: "with_custom_tool_call_output",
			request: map[string]interface{}{
				"model": "gpt-5.6-luna",
				"input": []interface{}{
					map[string]interface{}{
						"type":   "custom_tool_call_output",
						"output": strings.Repeat("tool result ", 3000),
					},
				},
			},
			minExpected: 8000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bodyBytes, _ := json.Marshal(tt.request)
			result := EstimateResponsesRequestTokens(bodyBytes)
			assert.False(t, result < tt.minExpected, "EstimateResponsesRequestTokens() = %d, want >= %d", result, tt.minExpected)
		})
	}
}

func TestEstimateGeminiRequestTokensSupportsWrappedRequest(t *testing.T) {
	direct := `{"contents":[{"parts":[{"text":"hello world"}]}],"systemInstruction":{"parts":[{"text":"请用中文回答"}]},"tools":[{"functionDeclarations":[{"name":"search"},{"name":"calculate"}]}]}`
	want, err := EstimateGeminiRequestTokens([]byte(direct))
	require.NoError(t, err, "直接请求估算失败: %v", err)
	require.False(t, want < 300, "两个工具声明未计入: tokens = %d", want)
	for _, body := range []string{
		`{"generateContentRequest":` + direct + `}`,
		`{"contents":[{"parts":[{"text":"不应重复计入"}]}],"generateContentRequest":` + direct + `}`,
	} {
		got, err := EstimateGeminiRequestTokens([]byte(body))
		require.NoError(t, err, "包装请求估算失败: %v", err)
		require.False(t, got != want, "包装请求计数 = %d，直接请求计数 = %d", got, want)
	}
	got, err := EstimateGeminiRequestTokens([]byte(`{"contents":[]}`))
	require.False(t, err != nil || got != 0, "空内容数组应可计数: tokens = %d, err = %v", got, err)
}

func TestEstimateGeminiRequestTokensRejectsInvalidStructure(t *testing.T) {
	for _, body := range []string{
		``, `null`, `[]`, `{}`, `{"contents":`,
		`{"contents":null}`, `{"contents":"hello"}`, `{"contents":[null]}`,
		`{"contents":[{"parts":[]}]}`, `{"contents":[{"parts":{}}]}`,
		`{"contents":[{"parts":[null]}]}`, `{"contents":[{"parts":[{}]}]}`,
		`{"contents":[{"parts":[{"text":123}]}]}`,
		`{"contents":[{"parts":[{"functionCall":{"args":[]}}]}]}`,
		`{"contents":[{"parts":[{"functionResponse":{"response":true}}]}]}`,
		`{"contents":[{"parts":[{"functionCall":null}]}]}`,
		`{"contents":[{"parts":[{"functionCall":{}}]}]}`,
		`{"contents":[{"parts":[{"functionCall":{"name":"search","args":null}}]}]}`,
		`{"contents":[{"parts":[{"functionResponse":{"name":"search","response":null}}]}]}`,
		`{"systemInstruction":{"parts":"hello"}}`, `{"tools":"hello"}`, `{"tools":[null]}`,
		`{"tools":[{"functionDeclarations":"hello"}]}`,
		`{"generateContentRequest":null}`, `{"generateContentRequest":[]}`,
		`{"generateContentRequest":{"contents":"hello"}}`,
	} {
		if got, err := EstimateGeminiRequestTokens([]byte(body)); err == nil {
			t.Errorf("请求 %q 未被拒绝，错误地返回 tokens = %d", body, got)
		}
	}
}

func TestEstimateGeminiRequestTokensCountsToolJSON(t *testing.T) {
	for _, function := range []struct {
		name    string
		payload string
	}{
		{"functionCall", "args"},
		{"functionResponse", "response"},
	} {
		for _, payload := range []string{
			`{"values":[` + strings.Repeat("12345,", 1023) + `12345]}`,
			`{"values":[` + strings.Repeat("true,", 1023) + `false]}`,
			`{"` + strings.Repeat("long_field_name", 256) + `":null}`,
		} {
			body := `{"contents":[{"parts":[{"` + function.name + `":{"name":"calculate","` + function.payload + `":` + payload + `}}]}]}`
			got, err := EstimateGeminiRequestTokens([]byte(body))
			require.NoError(t, err, "工具 JSON 估算失败: %v", err)
			assert.Falsef(t, got < 1000, "%s.%s 的数字、布尔值或字段名未完整计入: tokens = %d", function.name, function.payload, got)
		}
	}
}

func TestEstimateGeminiRequestTokensPreservesToolSchema(t *testing.T) {
	// 现有 Gemini 类型会清洗 $defs；计数必须保留客户端实际提供的 Schema。
	body := `{"contents":[],"tools":[{"functionDeclarations":[{"name":"search","parameters":{"type":"object","$defs":{"detail":{"description":"` + strings.Repeat("schema detail ", 1024) + `"}}}}]}]}`
	got, err := EstimateGeminiRequestTokens([]byte(body))
	require.NoError(t, err, "工具 Schema 估算失败: %v", err)
	require.False(t, got < 3000, "工具 Schema 被清洗或只计入固定下限: tokens = %d", got)
}

func TestEstimateGeminiRequestTokensSkipsOpaqueMediaPayload(t *testing.T) {
	for _, media := range []struct {
		prefix string
		suffix string
		quota  int
	}{
		{`{"inlineData":{"mimeType":"image/png","data":"`, `"}}`, estimatedImageTokens},
		{`{"inlineData":{"mimeType":"application/pdf","data":"`, `"}}`, estimatedFileTokens},
		{`{"fileData":{"mimeType":"application/pdf","fileUri":"`, `"}}`, estimatedFileTokens},
		{`{"functionResponse":{"name":"look","response":{"ok":true},"parts":[{"inlineData":{"mimeType":"image/png","data":"`, `"}}]}}`, estimatedImageTokens},
	} {
		var previous int
		for _, size := range []int{1024, 1024 * 1024} {
			body := `{"contents":[{"parts":[` + media.prefix + strings.Repeat("A", size) + media.suffix + `]}]}`
			got, err := EstimateGeminiRequestTokens([]byte(body))
			require.NoError(t, err, "媒体请求估算失败: %v", err)
			require.False(t, got < media.quota || got > media.quota+50, "媒体未按定额计数: tokens = %d, quota = %d", got, media.quota)
			require.False(t, previous != 0 && got != previous, "媒体载荷增长改变了计数: small = %d, large = %d", previous, got)
			previous = got
		}
	}
}

func TestEstimateRequestTokensSkipsOpaqueMediaPayload(t *testing.T) {
	pdfData := strings.Repeat("A", 1024*1024)
	imageData := strings.Repeat("B", 200000)
	prompt := "请阅读这个 PDF"

	tests := []struct {
		name        string
		request     map[string]interface{}
		maxExpected int
		minExpected int
		wantOpaque  bool
	}{
		{
			name: "messages_pdf_document",
			request: map[string]interface{}{
				"model": "claude-opus-4-6",
				"messages": []interface{}{
					map[string]interface{}{
						"role": "user",
						"content": []interface{}{
							map[string]interface{}{"type": "text", "text": prompt},
							map[string]interface{}{
								"type": "document",
								"source": map[string]interface{}{
									"type":       "base64",
									"media_type": "application/pdf",
									"data":       pdfData,
								},
							},
						},
					},
				},
			},
			minExpected: estimatedFileTokens,
			maxExpected: estimatedFileTokens + 200,
			wantOpaque:  true,
		},
		{
			name: "messages_image_block",
			request: map[string]interface{}{
				"model": "claude-opus-4-6",
				"messages": []interface{}{
					map[string]interface{}{
						"role": "user",
						"content": []interface{}{
							map[string]interface{}{"type": "text", "text": prompt},
							map[string]interface{}{
								"type": "image",
								"source": map[string]interface{}{
									"type":       "base64",
									"media_type": "image/png",
									"data":       imageData,
								},
							},
						},
					},
				},
			},
			minExpected: estimatedImageTokens,
			maxExpected: estimatedImageTokens + 200,
			wantOpaque:  true,
		},
		{
			name: "document_text_source_still_counts_text",
			request: map[string]interface{}{
				"model": "claude-opus-4-6",
				"messages": []interface{}{
					map[string]interface{}{
						"role": "user",
						"content": []interface{}{
							map[string]interface{}{
								"type": "document",
								"source": map[string]interface{}{
									"type": "text",
									"data": strings.Repeat("hello world ", 100),
								},
							},
						},
					},
				},
			},
			minExpected: 200,
			maxExpected: 800,
			wantOpaque:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bodyBytes, err := json.Marshal(tt.request)
			require.NoError(t, err, "marshal: %v", err)
			got := EstimateRequestTokens(bodyBytes)
			require.Falsef(t, got < tt.minExpected || got > tt.maxExpected, "EstimateRequestTokens() = %d, want %d..%d", got, tt.minExpected, tt.maxExpected)
			if RequestContainsOpaqueMedia(bodyBytes) != tt.wantOpaque {
				t.Fatalf("RequestContainsOpaqueMedia() = %v, want %v", RequestContainsOpaqueMedia(bodyBytes), tt.wantOpaque)
			}
		})
	}
}

func TestEstimateResponsesRequestTokensSkipsOpaqueMediaPayload(t *testing.T) {
	pdfData := strings.Repeat("A", 1024*1024)
	prompt := "summarize this file"

	tests := []struct {
		name        string
		request     map[string]interface{}
		maxExpected int
		minExpected int
		wantOpaque  bool
	}{
		{
			name: "responses_input_file",
			request: map[string]interface{}{
				"model": "gpt-5.4",
				"input": []interface{}{
					map[string]interface{}{
						"type": "message",
						"role": "user",
						"content": []interface{}{
							map[string]interface{}{"type": "input_text", "text": prompt},
							map[string]interface{}{
								"type":      "input_file",
								"filename":  "notes.pdf",
								"file_data": "data:application/pdf;base64," + pdfData,
							},
						},
					},
				},
			},
			minExpected: estimatedFileTokens,
			maxExpected: estimatedFileTokens + 200,
			wantOpaque:  true,
		},
		{
			name: "responses_unknown_item_with_file_data",
			request: map[string]interface{}{
				"model": "gpt-5.4",
				"input": []interface{}{
					map[string]interface{}{
						"type":      "document",
						"file_data": pdfData,
					},
				},
			},
			minExpected: estimatedFileTokens,
			maxExpected: estimatedFileTokens + 50,
			wantOpaque:  true,
		},
		{
			name: "responses_custom_tool_call_output_still_counts_text",
			request: map[string]interface{}{
				"model": "gpt-5.6-luna",
				"input": []interface{}{
					map[string]interface{}{
						"type":   "custom_tool_call_output",
						"output": strings.Repeat("tool result ", 3000),
					},
				},
			},
			minExpected: 8000,
			maxExpected: 20000,
			wantOpaque:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bodyBytes, err := json.Marshal(tt.request)
			require.NoError(t, err, "marshal: %v", err)
			got := EstimateResponsesRequestTokens(bodyBytes)
			require.Falsef(t, got < tt.minExpected || got > tt.maxExpected, "EstimateResponsesRequestTokens() = %d, want %d..%d", got, tt.minExpected, tt.maxExpected)
			if RequestContainsOpaqueMedia(bodyBytes) != tt.wantOpaque {
				t.Fatalf("RequestContainsOpaqueMedia() = %v, want %v", RequestContainsOpaqueMedia(bodyBytes), tt.wantOpaque)
			}
		})
	}
}
