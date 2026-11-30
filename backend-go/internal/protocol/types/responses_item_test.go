package types

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesRequestEnvelope_PreservesRawInputAndValidation(t *testing.T) {
	for _, input := range []string{`"中文 <>&"`, `[{"type":"future_tool","payload":{"id":9007199254740993}}]`, `[]`, `null`} {
		t.Run(input, func(t *testing.T) {
			body := []byte(`{"model":"m","stream":true,"temperature":0,"input":` + input + `}`)
			envelope, err := ParseResponsesRequestEnvelope(body)
			require.NoError(t, err)
			require.Equal(t, "m", envelope.Model)
			require.True(t, envelope.Stream)
			require.NotNil(t, envelope.Temperature)
			require.Zero(t, *envelope.Temperature)
			if input == "null" {
				require.Nil(t, envelope.Input)
			} else {
				require.Equal(t, input, string(envelope.Input.(json.RawMessage)))
			}
			var fullyDecoded ResponsesRequest
			require.NoError(t, json.Unmarshal(body, &fullyDecoded))
			if raw, ok := envelope.Input.(json.RawMessage); ok {
				decoder := json.NewDecoder(bytes.NewReader(raw))
				decoder.UseNumber()
				var value any
				require.NoError(t, decoder.Decode(&value))
				require.Equal(t, fullyDecoded.Input, value)
			}
		})
	}
	for _, body := range []string{`{"input":[`, `{"input":[]} {}`, `{"model":12,"input":[]}`, `{"stream":"yes","input":[]}`, `{"max_output_tokens":"large","input":[]}`} {
		_, err := ParseResponsesRequestEnvelope([]byte(body))
		require.Error(t, err, body)
	}
}

func BenchmarkResponsesRequestParsing(b *testing.B) {
	body := []byte(`{"model":"m","input":[{"role":"user","content":"` + strings.Repeat("history ", 128<<10) + `"}]}`)
	for _, envelope := range []bool{false, true} {
		b.Run(map[bool]string{false: "完整解析", true: "借用原始输入"}[envelope], func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				var request ResponsesRequest
				var err error
				if envelope {
					request, err = ParseResponsesRequestEnvelope(body)
				} else {
					err = json.Unmarshal(body, &request)
				}
				if err != nil || request.Model != "m" {
					b.Fatalf("解析请求失败: %v", err)
				}
			}
		})
	}
}

func TestResponsesItemPreservesNativeFields(t *testing.T) {
	for _, wire := range []string{
		`{"type":"file_search_call","queries":["query"],"results":[{"id":9007199254740993,"score":0.7}]}`,
		`{"type":"future_tool","input":{"value":true},"output":[],"arguments":{"annotations":"business"}}`,
		`{"type":"image_generation_call","result":"base64","quality":"high"}`,
		`{"type":"tool_search_call","arguments":{"query":"tool"},"execution":"client"}`,
	} {
		var item ResponsesItem
		require.NoError(t, json.Unmarshal([]byte(wire), &item))
		encoded, err := json.Marshal(item)
		require.NoError(t, err)
		// RawMessage 比较也覆盖大整数，避免 float64 掩盖精度丢失。
		var before, after map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(wire), &before))
		require.NoError(t, json.Unmarshal(encoded, &after))
		require.Equal(t, before, after)
	}
}

func TestResponsesItemRejectsMalformedKnownFields(t *testing.T) {
	for _, wire := range []string{`null`, `{"type":12}`, `{"type":"function_call","arguments":{}}`, `{"type":"tool_search_call","arguments":[]}`} {
		var item ResponsesItem
		require.Error(t, json.Unmarshal([]byte(wire), &item))
	}
}
