package converters

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/conversion"
)

func TestChannelOverrides_CompatibleThinking(t *testing.T) {
	options := &conversion.ConversionOptions{ServiceType: "claude", ExtraParams: map[string]string{
		"thinking.type": "enabled", "thinking.clear_thinking": "false", "reasoning_effort": "low",
	}}
	got, err := ApplyChannelRequestOverrides([]byte(`{"messages":[]}`), options, "")
	require.NoError(t, err)
	require.JSONEq(t, `{"messages":[],"thinking":{"type":"enabled","clear_thinking":false},"reasoning_effort":"low"}`, string(got))
}

func TestChannelOverridesPreserveHistoryAndNestedParameters(t *testing.T) {
	history := `[{"role":"assistant","content":[{"type":"thinking","signature":"sig","thinking":"saved"}],"id":9007199254740993}]`
	body := []byte(`{"model":"claude-sonnet-4-5","thinking":{"type":"enabled"},"reasoning":{"effort":"invalid"},"output_config":{"effort":"bad","other":1.2300e+40},"generationConfig":{"temperature":0.7},"messages":` + history + `}`)
	options := &conversion.ConversionOptions{ServiceType: "claude", ReasoningEffort: "high", ExtraParams: map[string]string{
		"output_config.effort": "low", "output_config.extra": "null", "seed": "9007199254740993",
	}}
	got, err := ApplyChannelRequestOverrides(body, options, "")
	require.NoError(t, err)
	require.Equal(t, history, gjson.GetBytes(got, "messages").Raw)
	require.Equal(t, "1.2300e+40", gjson.GetBytes(got, "output_config.other").Raw)
	require.Equal(t, "low", gjson.GetBytes(got, "output_config.effort").Str)
	require.Equal(t, "null", gjson.GetBytes(got, "output_config.extra").Raw)
	require.Equal(t, "9007199254740993", gjson.GetBytes(got, "seed").Raw)
	require.Equal(t, "adaptive", gjson.GetBytes(got, "thinking.type").Str)
	require.False(t, gjson.GetBytes(got, "reasoning").Exists())
	require.False(t, gjson.GetBytes(got, "generationConfig").Exists())
	require.Equal(t, "bad", gjson.GetBytes(body, "output_config.effort").Str)
}
