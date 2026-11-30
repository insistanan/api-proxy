package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesResponseReplacesOutputAndExtensionSnapshot(t *testing.T) {
	response := ResponsesResponse{Extra: map[string]interface{}{"output": []interface{}{map[string]interface{}{"text": "旧敏感正文"}}, "trace": "旧敏感扩展"}}
	require.NoError(t, json.Unmarshal([]byte(`{"id":"new","status":"completed","output":[{"type":"image_generation_call","result":"AQID","future":{"value":7}}],"trace":"已处理"}`), &response))
	data, err := json.Marshal(response)
	require.NoError(t, err)
	require.NotContains(t, string(data), "旧敏感")
	require.Contains(t, string(data), "已处理")
	require.Contains(t, string(data), `"result":"AQID"`)
	require.Contains(t, string(data), `"future"`)
	response.Output[0].Extra["result"] = json.RawMessage(`"BAUG"`)
	data, err = json.Marshal(response)
	require.NoError(t, err)
	require.Contains(t, string(data), "BAUG")
	require.NotContains(t, string(data), "AQID")
}

func TestResponsesResponseDecode_PreservesExtensionsAndUsagePresence(t *testing.T) {
	for _, usage := range []string{"", `,"usage":null`, `,"usage":{"input_tokens":7}`} {
		var response ResponsesResponse
		body := `{"id":"r","output":[{"type":"message","content":[{"type":"output_text","text":"正文"}]}],"trace":{"values":[1,true,null]},"future":null` + usage + `}`
		require.NoError(t, json.Unmarshal([]byte(body), &response))
		require.Equal(t, usage != "", response.UsagePresent)
		require.Equal(t, map[string]interface{}{"values": []interface{}{float64(1), true, nil}}, response.Extra["trace"])
		require.Contains(t, response.Extra, "future")
		require.NotContains(t, response.Extra, "output")
		require.NotContains(t, response.Extra, "usage")
		response.Output[0].Content = "处理后的正文"
		encoded, err := json.Marshal(response)
		require.NoError(t, err)
		var roundTrip ResponsesResponse
		require.NoError(t, json.Unmarshal(encoded, &roundTrip))
		require.Equal(t, response.Extra, roundTrip.Extra)
		require.Equal(t, "处理后的正文", roundTrip.Output[0].Content)
		// 复用同一对象时，缺省的扩展与 usage 不能从上轮残留。
		require.NoError(t, json.Unmarshal([]byte(`{"id":"next","output":[]}`), &response))
		require.Empty(t, response.Extra)
		require.False(t, response.UsagePresent)
	}
}
