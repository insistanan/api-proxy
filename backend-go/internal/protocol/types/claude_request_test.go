package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClaudeRequestDecode_ReplacesOnlyAfterSuccess(t *testing.T) {
	original := ClaudeRequest{Model: "previous", Tools: []ClaudeTool{{Name: "previous_tool"}}}
	for _, body := range []string{
		`{"model":"next","temperature":"invalid"}`,
		`{"model":"next","tools":{}}`,
		`{"model":"next","tools":[{"name":42}]}`,
	} {
		request := original
		require.Error(t, json.Unmarshal([]byte(body), &request))
		require.Equal(t, original, request)
	}
	for _, body := range []string{`{}`, `null`} {
		request := original
		require.NoError(t, json.Unmarshal([]byte(body), &request))
		require.Equal(t, ClaudeRequest{}, request)
	}
}

func TestClaudeRequestDecode_PreservesFieldsAndMixedTools(t *testing.T) {
	body := []byte(`{"model":"claude","messages":[{"role":"user","content":"hello"}],"system":[{"type":"text","text":"instructions"}],"max_tokens":10,"max_completion_tokens":20,"temperature":0,"top_p":0,"top_k":0,"stop_sequences":["stop"],"stream":true,"TOOLS":["search",{"name":"calculate","input_schema":{"type":"object"}},null,""],"tool_choice":{"type":"auto"},"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"metadata":{"user_id":"user"}}`)
	var request ClaudeRequest
	require.NoError(t, json.Unmarshal(body, &request))
	require.Len(t, request.Tools, 2)
	require.Equal(t, "search", request.Tools[0].Name)
	require.Equal(t, "object", request.Tools[0].InputSchema.(map[string]interface{})["type"])
	require.Equal(t, "calculate", request.Tools[1].Name)

	// tools 兼容解码之外的字段必须完整往返，包括显式零值指针。
	encoded, err := json.Marshal(request)
	require.NoError(t, err)
	var before, after map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &before))
	require.NoError(t, json.Unmarshal(encoded, &after))
	delete(before, "TOOLS")
	delete(after, "tools")
	require.Equal(t, before, after)
}

func BenchmarkClaudeRequestDecode(b *testing.B) {
	body := []byte(`{"model":"claude","messages":[{"role":"user","content":"hello"}],"temperature":0,"tools":["search",{"name":"calculate","input_schema":{"type":"object","properties":{"value":{"type":"number"}}}}]}`)
	b.ReportAllocs()
	for b.Loop() {
		var request ClaudeRequest
		if err := json.Unmarshal(body, &request); err != nil {
			b.Fatal(err)
		}
	}
}
