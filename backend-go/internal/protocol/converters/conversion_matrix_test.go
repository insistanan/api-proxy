package converters

import (
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestGeminiToChat_UsesTargetBudgetField(t *testing.T) {
	for _, model := range []string{"gpt-5", "o3", "gpt-4o", "kimi-k2"} {
		t.Run(model, func(t *testing.T) {
			req := &types.GeminiRequest{GenerationConfig: &types.GeminiGenerationConfig{MaxOutputTokens: 4096}}
			body, err := ConvertGeminiRequestToUpstream(req, model, "openai", nil)
			require.NoError(t, err)
			field, absent := "max_completion_tokens", "max_tokens"
			if model == "gpt-4o" {
				field, absent = absent, field
			}
			require.Equal(t, 4096, body[field])
			require.NotContains(t, body, absent)
		})
	}
}

func BenchmarkProtocolRequestMatrix(b *testing.B) {
	b.Run("ResponsesChat", func(b *testing.B) {
		body := []byte(`{"model":"alias","max_output_tokens":4096,"input":"hello"}`)
		b.ReportAllocs()
		for b.Loop() {
			if _, err := convertResponsesRequestToOpenAIChat("gpt-5", body, false, nil, nil, &conversion.ConversionOptions{DisablePromptCacheKey: true}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("GeminiChat", func(b *testing.B) {
		req := &types.GeminiRequest{GenerationConfig: &types.GeminiGenerationConfig{MaxOutputTokens: 4096}}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ConvertGeminiRequestToUpstream(req, "gpt-5", "openai", nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestGeminiToChat_ParameterlessFunctionHasObjectSchema(t *testing.T) {
	req := &types.GeminiRequest{Tools: []types.GeminiTool{{FunctionDeclarations: []types.GeminiFunctionDeclaration{{Name: "clock"}}}}}
	body, err := ConvertGeminiRequestToUpstream(req, "gpt-4o", "openai", nil)
	require.NoError(t, err)
	tools := body["tools"].([]map[string]interface{})
	parameters := tools[0]["function"].(map[string]interface{})["parameters"]
	require.NotNil(t, parameters)
	require.Equal(t, "object", parameters.(map[string]interface{})["type"])
}

func TestChatBudgetOverride_RejectsConflictingChannelLimits(t *testing.T) {
	_, err := ApplyChannelExtraParams([]byte(`{"model":"gpt-5"}`), &conversion.ConversionOptions{
		ServiceType: "openai", ExtraParams: map[string]string{"max_tokens": "4096", "max_completion_tokens": "8192"},
	})
	var invalid *conversion.OptionsError
	require.ErrorAs(t, err, &invalid)
}
