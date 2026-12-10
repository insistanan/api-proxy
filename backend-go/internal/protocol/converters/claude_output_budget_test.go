package converters

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestResponsesClaudeBudget_ChannelOverridesBeforeThinking(t *testing.T) {
	for _, clientBudget := range []int{0, 1024, 32768} {
		t.Run(strconv.Itoa(clientBudget), func(t *testing.T) {
			req := &types.ResponsesRequest{
				Model: "deepseek", Input: "hello", MaxOutputTokens: clientBudget,
				Reasoning: map[string]interface{}{"effort": "high"},
			}
			upstream := &conversion.ConversionOptions{ExtraParams: map[string]string{"max_tokens": "8192"}}
			body, err := json.Marshal(req)
			require.NoError(t, err)
			converted, err := ConvertResponsesRequestToUpstream("claude", req.Model, body, false, nil, req, upstream)
			require.NoError(t, err)
			require.Equal(t, int64(8192), gjson.GetBytes(converted, "max_tokens").Int())
			require.Equal(t, int64(ReasoningBudgetTokens("high", 8192)), gjson.GetBytes(converted, "thinking.budget_tokens").Int())
			require.Equal(t, clientBudget, req.MaxOutputTokens, "候选渠道不能污染原请求")
		})
	}
}

func TestResponsesClaudeBudget_InvalidChannelBudget(t *testing.T) {
	for _, value := range []string{"0", "-1", "1.5", "null", "true", `"8192"`, "{}", "9223372036854775808"} {
		t.Run(value, func(t *testing.T) {
			upstream := &conversion.ConversionOptions{ExtraParams: map[string]string{"max_tokens": value}}
			_, err := (&ClaudeConverter{Upstream: upstream}).ToProviderRequest(nil, &types.ResponsesRequest{
				Model: "deepseek", Input: "hello", MaxOutputTokens: 4096,
			})
			var invalid *conversion.OptionsError
			require.ErrorAs(t, err, &invalid, "非法渠道预算应明确报配置错误")
		})
	}
}

func TestClaudeOutputBudget_DefaultAndExplicit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output int
		legacy int
		want   int
	}{
		{"omitted", 0, 0, 65536},
		{"explicit", 2048, 0, 2048},
		{"legacy", 0, 4096, 4096},
		{"precedence", 2048, 4096, 2048},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := (&ClaudeConverter{}).ToProviderRequest(nil, &types.ResponsesRequest{
				Model: "deepseek", Input: "hello", MaxOutputTokens: tc.output, MaxTokens: tc.legacy,
			})
			require.NoError(t, err)
			require.Equal(t, tc.want, result.(map[string]interface{})["max_tokens"])
		})
	}
	gemini, err := ConvertGeminiRequestToUpstream(&types.GeminiRequest{}, "unknown", "claude", nil)
	require.NoError(t, err)
	require.Equal(t, 65536, gemini["max_tokens"])
}

func TestClaudeOutputBudget_AcceptsJSONIntegralNumbers(t *testing.T) {
	for _, value := range []string{"8192", "8192.0", "8.192e3"} {
		budget, err := claudeOutputBudgetFromSource(&conversion.ConversionOptions{
			ExtraParams: map[string]string{"max_tokens": value},
		})
		require.NoError(t, err)
		require.Equal(t, 8192, budget)
	}
}

func TestGeminiClaudeBudget_ChannelOverridesBeforeThinking(t *testing.T) {
	for _, clientBudget := range []int{0, 1024, 32768} {
		t.Run(strconv.Itoa(clientBudget), func(t *testing.T) {
			req := &types.GeminiRequest{GenerationConfig: &types.GeminiGenerationConfig{
				MaxOutputTokens: clientBudget,
				ThinkingConfig:  &types.GeminiThinkingConfig{ThinkingLevel: "high"},
			}}
			upstream := &conversion.ConversionOptions{ExtraParams: map[string]string{"max_tokens": "8192"}}
			result, err := ConvertGeminiRequestToUpstream(req, "deepseek", "claude", upstream)
			require.NoError(t, err)
			require.Equal(t, 8192, result["max_tokens"])
			require.Equal(t, ReasoningBudgetTokens("high", 8192), result["thinking"].(map[string]interface{})["budget_tokens"])
			require.Equal(t, clientBudget, req.GenerationConfig.MaxOutputTokens)
		})
	}
}

func TestResponsesClaudeBudget_InvalidClientBudgetRemainsExplicit(t *testing.T) {
	for _, value := range []string{"0", "-1", "1.5"} {
		body := []byte(`{"model":"deepseek","input":"hello","max_output_tokens":` + value + `}`)
		var req types.ResponsesRequest
		if err := json.Unmarshal(body, &req); err != nil {
			require.Equal(t, "1.5", value)
			continue
		}
		_, err := ConvertResponsesRequestToUpstream("claude", req.Model, body, false, nil, &req, nil)
		require.Error(t, err)
	}
}

func BenchmarkResponsesClaudeBudget(b *testing.B) {
	req := &types.ResponsesRequest{Model: "deepseek", Input: "hello", MaxOutputTokens: 8192}
	converter := &ClaudeConverter{}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := converter.ToProviderRequest(nil, req); err != nil {
			b.Fatal(err)
		}
	}
}
