package converters

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

func responsesToolOutputBody(output string) string {
	return `{"model":"m","max_output_tokens":4096,"input":[` +
		`{"role":"user","content":"shot"},` +
		`{"type":"function_call","call_id":"c1","name":"snap","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"c1","output":` + output + `}]}`
}

const (
	toolOutputText      = `{"type":"input_text","text":"see"}`
	toolOutputDataImage = `{"type":"input_image","image_url":"data:image/png;base64,AQID"}`
	toolOutputURLImage  = `{"type":"input_image","image_url":"https://example.test/a.png"}`
)

func TestResponsesMultimodalToolOutputToClaude(t *testing.T) {
	raw, err := dispatchRequest(t, "claude", responsesToolOutputBody(`[`+toolOutputText+`,`+toolOutputDataImage+`]`), nil)
	require.NoError(t, err)
	result := gjson.GetBytes(raw, `messages.#(role=="user")#.content.#(type=="tool_result")|0`)
	require.True(t, result.Exists(), string(raw))
	require.Equal(t, "c1", result.Get("tool_use_id").String())
	require.Equal(t, "text", result.Get("content.0.type").String())
	require.Equal(t, "see", result.Get("content.0.text").String())
	require.Equal(t, "image", result.Get("content.1.type").String())
	require.Equal(t, "base64", result.Get("content.1.source.type").String())
	require.Equal(t, "AQID", result.Get("content.1.source.data").String())

	raw, err = dispatchRequest(t, "claude", responsesToolOutputBody(`[`+toolOutputURLImage+`]`), nil)
	require.NoError(t, err)
	require.Equal(t, "url", gjson.GetBytes(raw, `messages.#(role=="user")#.content.#(type=="tool_result")|0.content.0.source.type`).String(), string(raw))
}

func TestResponsesMultimodalToolOutputToGemini(t *testing.T) {
	raw, err := dispatchRequest(t, "gemini", responsesToolOutputBody(`[`+toolOutputText+`,`+toolOutputDataImage+`]`), nil)
	require.NoError(t, err)
	response := gjson.GetBytes(raw, `contents.#.parts.#.functionResponse|@flatten|0`)
	require.True(t, response.Exists(), string(raw))
	require.Equal(t, "see", response.Get("response.result").String())
	require.Equal(t, "image/png", response.Get("parts.0.inlineData.mimeType").String())
	require.Equal(t, "AQID", response.Get("parts.0.inlineData.data").String())

	_, err = dispatchRequest(t, "gemini", responsesToolOutputBody(`[`+toolOutputURLImage+`]`), nil)
	require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
}

func TestResponsesMultimodalToolOutputToChatUsesFollowUpUserMessage(t *testing.T) {
	raw, err := dispatchRequest(t, "openai", responsesToolOutputBody(`[`+toolOutputText+`,`+toolOutputDataImage+`]`), nil)
	require.NoError(t, err)
	tool := gjson.GetBytes(raw, `messages.#(role=="tool")`)
	require.Equal(t, "c1", tool.Get("tool_call_id").String())
	require.Contains(t, tool.Get("content").String(), "see")
	require.NotContains(t, tool.Get("content").String(), "AQID")
	last := gjson.GetBytes(raw, "messages.@reverse.0")
	require.Equal(t, "user", last.Get("role").String(), string(raw))
	require.Contains(t, last.Get("content.0.text").String(), "c1")
	require.Equal(t, "data:image/png;base64,AQID", last.Get("content.1.image_url.url").String())
}

func TestResponsesParallelToolOutputsKeepToolMessagesContiguousForChat(t *testing.T) {
	body := `{"model":"m","max_output_tokens":4096,"input":[` +
		`{"role":"user","content":"go"},` +
		`{"type":"function_call","call_id":"c1","name":"a","arguments":"{}"},` +
		`{"type":"function_call","call_id":"c2","name":"b","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"c1","output":[` + toolOutputDataImage + `]},` +
		`{"type":"function_call_output","call_id":"c2","output":"plain"}]}`
	raw, err := dispatchRequest(t, "openai", body, nil)
	require.NoError(t, err)
	roles := gjson.GetBytes(raw, "messages.#.role").Array()
	var got []string
	for _, role := range roles {
		got = append(got, role.String())
	}
	require.Equal(t, []string{"user", "assistant", "tool", "tool", "user"}, got, string(raw))
}

func TestResponsesToolOutputBadImageRejectedByChat(t *testing.T) {
	_, err := dispatchRequest(t, "openai", responsesToolOutputBody(`[{"type":"input_image"}]`), nil)
	require.Error(t, err)
}

func TestResponsesTextToolOutputKeepsPlainPath(t *testing.T) {
	for _, target := range []string{"claude", "gemini", "openai"} {
		_, err := dispatchRequest(t, target, responsesToolOutputBody(`"done"`), nil)
		require.NoError(t, err, target)
	}
}
