package converters

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

const additionalToolsInput = `[{"type":"additional_tools","id":"tools_1","role":"developer","tools":[{"type":"namespace","name":"workspace","tools":[{"type":"function","name":"inspect","description":"Inspect a file","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}},{"type":"custom","name":"edit","description":"Edit a file","format":{"type":"text"}}]}]}]`

func TestResponsesAdditionalToolsAcrossTargets(t *testing.T) {
	for _, target := range []string{"claude", "openai", "gemini"} {
		for _, history := range []bool{false, true} {
			name := target + "/input"
			if history {
				name = target + "/session"
			}
			t.Run(name, func(t *testing.T) {
				body := []byte(`{"model":"m","max_output_tokens":4096,"tools":[{"type":"function","name":"base","parameters":{"type":"object"}}],"input":` + additionalToolsInput + `}`)
				var req types.ResponsesRequest
				require.NoError(t, json.Unmarshal(body, &req))
				var sess *types.Session
				if history {
					items, err := parseResponsesInput(req.Input)
					require.NoError(t, err)
					sess = &types.Session{Messages: items}
					req.Input = "continue"
				} else {
					req.Input = append(req.Input.([]interface{}), map[string]interface{}{"role": "user", "content": "continue"})
				}
				body, err := json.Marshal(req)
				require.NoError(t, err)
				raw, err := ConvertResponsesRequestToUpstream(target, "m", body, false, sess, &req, nil)
				require.NoError(t, err)
				require.NotContains(t, string(raw), "additional_tools")
				toolsPath, messagesPath := "tools", "messages"
				switch target {
				case "openai":
					toolsPath = "tools.#.function"
				case "gemini":
					toolsPath, messagesPath = "tools.0.functionDeclarations", "contents"
				}
				tools := gjson.GetBytes(raw, toolsPath).Array()
				require.Len(t, tools, 3)
				require.Equal(t, "base", tools[0].Get("name").String())
				require.Equal(t, "workspace__inspect", tools[1].Get("name").String())
				require.Equal(t, "workspace__edit", tools[2].Get("name").String())
				schema := "parameters"
				switch target {
				case "claude":
					schema = "input_schema"
				case "gemini":
					schema = "parametersJsonSchema"
				}
				require.Equal(t, "path", tools[1].Get(schema+".required.0").String())
				require.Equal(t, "string", tools[2].Get(schema+".properties.input.type").String())
				require.Len(t, gjson.GetBytes(raw, messagesPath).Array(), 1, "工具声明不能成为消息")

				context, err := NewResponseToolContext(&req, sess)
				require.NoError(t, err)
				tool := responseTools(nil, context)["workspace__edit"]
				require.Equal(t, responseToolKindCustom, tool.Kind)
				require.Equal(t, "workspace", tool.Namespace)
				require.Equal(t, "edit", tool.OriginalName)
				restored, err := restoreResponseToolItem(types.ResponsesItem{Type: "function_call", Name: "workspace__edit", CallID: "edit_1", Arguments: `{"input":"patch text"}`}, responseTools(nil, context))
				require.NoError(t, err)
				require.Equal(t, "custom_tool_call", restored.Type)
				require.Equal(t, "workspace", restored.Namespace)
				require.Equal(t, "edit", restored.Name)
				require.Equal(t, "patch text", restored.Content)
			})
		}
	}
}

func TestResponsesAdditionalToolsValidation(t *testing.T) {
	for _, target := range []string{"claude", "openai", "gemini"} {
		for _, tools := range []string{`null`, `{}`, `[42]`, `[{"type":"function"}]`} {
			_, err := dispatchRequest(t, target, `{"model":"m","max_output_tokens":4096,"input":[{"type":"additional_tools","tools":`+tools+`},{"role":"user","content":"go"}]}`, nil)
			var invalid *types.InvalidRequestError
			require.ErrorAs(t, err, &invalid, "%s: %s", target, tools)
		}
		_, err := dispatchRequest(t, target, `{"model":"m","max_output_tokens":4096,"tools":[{"type":"function","name":"workspace__edit"}],"input":`+additionalToolsInput+`}`, nil)
		require.True(t, types.IsUnsupportedProtocol(err), "%s: %v", target, err)
		_, err = dispatchRequest(t, target, `{"model":"m","max_output_tokens":4096,"input":[{"type":"additional_tools"}]}`, nil)
		var invalid *types.InvalidRequestError
		require.ErrorAs(t, err, &invalid, target)
		_, err = dispatchRequest(t, target, `{"model":"m","max_output_tokens":4096,"tools":[{"type":"function","name":"inspect","description":"first"}],"input":[{"type":"additional_tools","tools":[{"type":"function","name":"inspect","description":"different"}]}]}`, nil)
		require.ErrorAs(t, err, &invalid, target)
	}
}

func TestResponsesAdditionalToolsHostedSearch(t *testing.T) {
	for _, target := range []string{"claude", "openai", "gemini"} {
		for _, tools := range []string{`[{"type":"web_search"}]`, `[{"type":"web_search"},{"type":"function","name":"inspect","parameters":{"type":"object"}}]`} {
			body := `{"model":"m","max_output_tokens":4096,"input":[{"type":"additional_tools","tools":` + tools + `},{"role":"user","content":"go"}]}`
			raw, err := dispatchRequest(t, target, body, nil)
			require.NoError(t, err, "%s: %s", target, tools)
			require.NotContains(t, string(raw), "web_search")
			require.NotContains(t, string(raw), "additional_tools")
			if len(tools) > len(`[{"type":"web_search"}]`) {
				require.Contains(t, string(raw), "inspect")
			}
		}
	}
	for _, target := range []string{"claude", "openai", "gemini"} {
		body := `{"model":"m","max_output_tokens":4096,"tool_choice":{"type":"function","name":"inspect"},"input":[{"type":"additional_tools","tools":[{"type":"web_search"},{"type":"function","name":"inspect","parameters":{"type":"object"}}]},{"role":"user","content":"go"}]}`
		raw, err := dispatchRequest(t, target, body, nil)
		require.NoError(t, err, target)
		path := "tool_choice.name"
		switch target {
		case "openai":
			path = "tool_choice.function.name"
		case "gemini":
			path = "toolConfig.functionCallingConfig.allowedFunctionNames.0"
		}
		require.Equal(t, "inspect", gjson.GetBytes(raw, path).String(), "移除内置搜索不能清除剩余工具的选择约束: %s", target)
	}
}

func TestResponsesAdditionalToolsNativePreserved(t *testing.T) {
	body := `{"model":"m","input":` + additionalToolsInput + `}`
	raw, err := dispatchRequest(t, "responses", body, nil)
	require.NoError(t, err)
	require.JSONEq(t, additionalToolsInput, gjson.GetBytes(raw, "input").Raw)
}

func TestResponsesAdditionalToolsRawContext(t *testing.T) {
	context := responseTools([]byte(`{"input":` + additionalToolsInput + `}`))
	require.Equal(t, responseToolKindCustom, context["workspace__edit"].Kind)
	require.Equal(t, "edit", context["workspace__edit"].OriginalName)
}

func BenchmarkResponsesToolDefinitions(b *testing.B) {
	for _, input := range []string{`[{"role":"user","content":"go"}]`, additionalToolsInput} {
		name := "regular"
		if input == additionalToolsInput {
			name = "additional"
		}
		b.Run(name, func(b *testing.B) {
			var req types.ResponsesRequest
			if err := json.Unmarshal([]byte(`{"tools":[{"type":"function","name":"base","parameters":{"type":"object"}}],"input":`+input+`}`), &req); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if _, err := collectResponsesToolDefinitions(req.Tools, req.Input); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
