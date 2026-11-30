package responses

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestResponsesRawInput_ValidatesWithoutChangingHistoryItems(t *testing.T) {
	for _, input := range []string{
		`"text"`, `[]`, `[{"role":"user","content":"中文"}]`,
		`[{"type":"function_call","call_id":"a","name":"exec","arguments":"{}"},{"type":"future_tool","payload":{"id":9007199254740993}}]`,
		`null`, `{}`, `[null]`, `[42]`, `[{"content":"missing type"}]`, `[{"type":12}]`, `[{"type":"function_call","arguments":{}}]`,
	} {
		t.Run(input, func(t *testing.T) {
			var request types.ResponsesRequest
			require.NoError(t, json.Unmarshal([]byte(`{"input":`+input+`}`), &request))
			expected, expectedErr := parseInputToItems(request.Input)
			raw := json.RawMessage(input)
			_, validationErr := validateResponsesInput(raw)
			actual, err := parseInputToItems(raw)
			if expectedErr != nil {
				require.Error(t, validationErr)
				require.Error(t, err)
				return
			}
			require.NoError(t, validationErr)
			require.NoError(t, err)
			require.Equal(t, expected, actual)
		})
	}
	prompts, err := validateResponsesInput(json.RawMessage(`[{"role":"user","content":"first"},{"type":"function_call_output","output":"tool"},{"role":"user","content":"first"},{"role":"user","content":"second"},{"role":"user","content":"third"},{"role":"user","content":"fourth"}]`))
	require.NoError(t, err)
	require.Equal(t, []string{"first", "second", "third"}, prompts)
}

func TestDeliveredToolCollectorRequiresCompleteParameters(t *testing.T) {
	for _, tc := range []struct {
		name, item string
		want       bool
	}{
		{"自定义工具", `{"type":"custom_tool_call","call_id":"a","name":"exec","input":"command"}`, true},
		{"函数工具", `{"type":"function_call","call_id":"a","name":"exec","arguments":"{}"}`, true},
		{"参数不完整", `{"type":"function_call","call_id":"a","name":"exec","arguments":"{"}`, false},
		{"身份缺失", `{"type":"function_call","status":"completed","arguments":"{}"}`, false},
		{"普通消息", `{"type":"message","status":"completed"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newResponsesStreamSessionCollector()
			c.consumeEvent("data: {\"type\":\"response.output_item.done\",\"item\":" + tc.item + "}\n\n")
			require.Equal(t, tc.want, c.output.HasCompletedTool())
		})
	}
}
