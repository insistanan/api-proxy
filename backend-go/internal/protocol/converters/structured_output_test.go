package converters

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

const structuredSchema = `{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`

func TestResponsesTextFormatMapsToEveryTarget(t *testing.T) {
	body := func(format string) string {
		return `{"model":"m","max_output_tokens":4096,"input":"hi","text":{"format":` + format + `}}`
	}
	schemaFormat := `{"type":"json_schema","name":"answer","strict":true,"schema":` + structuredSchema + `}`

	tests := []struct {
		name, target, format string
		path                 string
		want                 string
	}{
		{"schema claude", "claude", schemaFormat, "output_config.format", `{"type":"json_schema","schema":` + structuredSchema + `}`},
		{"schema chat", "openai", schemaFormat, "response_format", `{"type":"json_schema","json_schema":{"name":"answer","schema":` + structuredSchema + `,"strict":true}}`},
		{"object chat", "openai", `{"type":"json_object"}`, "response_format", `{"type":"json_object"}`},
		{"schema gemini", "gemini", schemaFormat, "generationConfig.responseJsonSchema", structuredSchema},
		{"object gemini", "gemini", `{"type":"json_object"}`, "generationConfig.responseMimeType", `"application/json"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := dispatchRequest(t, tc.target, body(tc.format), nil)
			require.NoError(t, err)
			got := gjson.GetBytes(raw, tc.path)
			require.True(t, got.Exists(), string(raw))
			require.JSONEq(t, tc.want, got.Raw)
		})
	}

	t.Run("schema gemini mime type", func(t *testing.T) {
		raw, err := dispatchRequest(t, "gemini", body(schemaFormat), nil)
		require.NoError(t, err)
		require.Equal(t, "application/json", gjson.GetBytes(raw, "generationConfig.responseMimeType").String())
	})
	t.Run("plain text is a no-op", func(t *testing.T) {
		for _, target := range []string{"claude", "openai", "gemini"} {
			raw, err := dispatchRequest(t, target, body(`{"type":"text"}`), nil)
			require.NoError(t, err, target)
			require.NotContains(t, string(raw), "response_format")
			require.NotContains(t, string(raw), "output_config")
			require.NotContains(t, string(raw), "responseMimeType")
		}
	})
	t.Run("json_object has no schema for claude", func(t *testing.T) {
		_, err := dispatchRequest(t, "claude", body(`{"type":"json_object"}`), nil)
		require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
	})
	t.Run("unknown type is rejected", func(t *testing.T) {
		for _, target := range []string{"claude", "openai", "gemini"} {
			_, err := dispatchRequest(t, target, body(`{"type":"future"}`), nil)
			require.True(t, types.IsUnsupportedProtocol(err), target)
		}
	})
	t.Run("missing schema is invalid", func(t *testing.T) {
		_, err := dispatchRequest(t, "openai", body(`{"type":"json_schema","name":"x"}`), nil)
		var invalid *types.InvalidRequestError
		require.ErrorAs(t, err, &invalid)
	})
}

func geminiStructuredRequest(t *testing.T, config string) *types.GeminiRequest {
	t.Helper()
	var request types.GeminiRequest
	raw := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":4096,` + config + `}}`
	require.NoError(t, json.Unmarshal([]byte(raw), &request))
	return &request
}

func TestGeminiStructuredOutputMapsToEveryTarget(t *testing.T) {
	schemaConfig := `"responseMimeType":"application/json","responseJsonSchema":` + structuredSchema
	request := geminiStructuredRequest(t, schemaConfig)

	claude, err := ConvertGeminiRequestToUpstream(request, "m", "claude", nil)
	require.NoError(t, err)
	raw, err := json.Marshal(claude)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"json_schema","schema":`+structuredSchema+`}`, gjson.GetBytes(raw, "output_config.format").Raw)

	chat, err := ConvertGeminiRequestToUpstream(request, "m", "openai", nil)
	require.NoError(t, err)
	raw, err = json.Marshal(chat)
	require.NoError(t, err)
	require.Equal(t, "json_schema", gjson.GetBytes(raw, "response_format.type").String())
	require.JSONEq(t, structuredSchema, gjson.GetBytes(raw, "response_format.json_schema.schema").Raw)

	responses, err := ConvertGeminiRequestToUpstream(request, "m", "responses", nil)
	require.NoError(t, err)
	raw, err = json.Marshal(responses)
	require.NoError(t, err)
	require.Equal(t, "json_schema", gjson.GetBytes(raw, "text.format.type").String())
	require.JSONEq(t, structuredSchema, gjson.GetBytes(raw, "text.format.schema").Raw)

	// 只有 mimeType 时：Chat/Responses 用 json_object，Claude 无法表达。
	mimeOnly := geminiStructuredRequest(t, `"responseMimeType":"application/json"`)
	chat, err = ConvertGeminiRequestToUpstream(mimeOnly, "m", "openai", nil)
	require.NoError(t, err)
	raw, err = json.Marshal(chat)
	require.NoError(t, err)
	require.Equal(t, "json_object", gjson.GetBytes(raw, "response_format.type").String())
	_, err = ConvertGeminiRequestToUpstream(mimeOnly, "m", "claude", nil)
	require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
}

func TestGeminiStructuredOutputContract(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		ok           bool
	}{
		{"json schema", `"responseMimeType":"application/json","responseJsonSchema":` + structuredSchema, true},
		{"plain text", `"responseMimeType":"text/plain"`, true},
		{"openapi responseSchema", `"responseMimeType":"application/json","responseSchema":` + structuredSchema, false},
		{"enum mime", `"responseMimeType":"text/x.enum"`, false},
		{"modalities", `"responseModalities":["IMAGE"]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := geminiStructuredRequest(t, tc.config)
			for _, target := range []string{"openai", "responses"} {
				err := validateGeminiConversion(request, target)
				if tc.ok {
					require.NoError(t, err, target)
				} else {
					require.True(t, types.IsUnsupportedProtocol(err), "%s: %v", target, err)
				}
			}
		})
	}
	t.Run("schema without mime type is invalid", func(t *testing.T) {
		request := geminiStructuredRequest(t, `"responseJsonSchema":`+structuredSchema)
		_, err := ConvertGeminiRequestToUpstream(request, "m", "openai", nil)
		var invalid *types.InvalidRequestError
		require.ErrorAs(t, err, &invalid)
	})
}
