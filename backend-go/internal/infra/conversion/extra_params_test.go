package conversion

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeExtraParams(t *testing.T) {
	got, err := NormalizeExtraParams(map[string]string{" seed ": " 7 ", "generationConfig.topK": "40"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"seed": "7", "generationConfig.topK": "40"}, got)

	empty, err := NormalizeExtraParams(map[string]string{})
	require.NoError(t, err)
	require.Nil(t, empty)
}

func TestNormalizeExtraParamsRejectsInvalid(t *testing.T) {
	cases := map[string]map[string]string{
		"空键":       {"  ": "1"},
		"保留字段":     {"model": "x"},
		"保留字段子路径":  {"messages.0": "x"},
		"通配符":      {"a.*": "1"},
		"空路径段":     {"a..b": "1"},
		"裁剪后重复":    {"seed": "1", " seed": "2"},
		"互为前缀":     {"reasoning": "{}", "reasoning.summary": "\"auto\""},
		"非法 JSON":  {"x": "{bad"},
		"stream选项": {"stream_options.include_usage": "false"},
	}
	for name, params := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NormalizeExtraParams(params)
			require.Error(t, err)
		})
	}
}

func TestParseExtraParamsTypes(t *testing.T) {
	got, err := ParseExtraParams(map[string]string{"a": "true", "b": "1.5", "c": "text", "d": `"false"`, "e": `{"k":[1]}`, "f": "007"})
	require.NoError(t, err)
	require.Equal(t, true, got["a"])
	require.Equal(t, "1.5", got["b"].(interface{ String() string }).String())
	require.Equal(t, "text", got["c"])
	require.Equal(t, "false", got["d"])
	require.IsType(t, map[string]interface{}{}, got["e"])
	require.Equal(t, "007", got["f"], "前导零不是 JSON 数字，保持字符串")
}
