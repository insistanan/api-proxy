package converters

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestResponsesModes_PreserveHistoryAndDeduplicate(t *testing.T) {
	const history = `[{"type":"reasoning","encrypted_content":"opaque"},{"type":"clock_call","id":"old"}]`
	const function = `{"type":"function","name":"clock","parameters":{"maximum":9007199254740993}}`
	const original = `{"input":` + history + `,"service_tier":"priority","service_tier":"fast","reasoning_effort":"high","reasoning":{"effort":"low","summary":"auto","experimental":{"other":1.2300e+40,"persistent":{"deadline":"24h"}}},"tools":[{"type":"clock"},` + function + `,{"type":"clock"}]}`
	body := []byte(original)
	on, err := ApplyResponsesModes(body, "on", "on")
	require.NoError(t, err)
	require.Equal(t, original, string(body))
	require.Equal(t, 1, strings.Count(string(on), `"service_tier"`))
	require.Equal(t, "fast", gjson.GetBytes(on, "service_tier").Str)
	require.Equal(t, "24h", gjson.GetBytes(on, persistentPath+".deadline").Str)
	require.False(t, gjson.GetBytes(on, "reasoning.effort").Exists())
	require.False(t, gjson.GetBytes(on, "reasoning_effort").Exists())
	require.Equal(t, `[{"type":"clock"},`+function+`]`, gjson.GetBytes(on, "tools").Raw)
	again, err := ApplyResponsesModes(on, "on", "on")
	require.NoError(t, err)
	require.Equal(t, on, again)

	off, err := ApplyResponsesModes(on, "off", "off")
	require.NoError(t, err)
	require.Equal(t, "default", gjson.GetBytes(off, "service_tier").Str)
	require.False(t, gjson.GetBytes(off, persistentPath).Exists())
	require.Equal(t, `[`+function+`]`, gjson.GetBytes(off, "tools").Raw)
	require.Equal(t, history, gjson.GetBytes(off, "input").Raw)
	require.Equal(t, "auto", gjson.GetBytes(off, "reasoning.summary").Str)
	require.Equal(t, "1.2300e+40", gjson.GetBytes(off, "reasoning.experimental.other").Raw)
}

func TestResponsesModes_OptionalFieldsAndErrors(t *testing.T) {
	for _, raw := range []string{`{}`, `{"reasoning":null,"tools":null}`, `{"reasoning":{"experimental":null}}`, `{"reasoning":{"experimental":{"persistent":null}}}`} {
		on, err := ApplyResponsesModes([]byte(raw), "inherit", "on")
		require.NoError(t, err, raw)
		require.JSONEq(t, `{"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"tools":[{"type":"clock"}]}`, string(on))
		off, err := ApplyResponsesModes(on, "inherit", "off")
		require.NoError(t, err)
		require.JSONEq(t, `{"tools":[]}`, string(off))
	}
	for _, raw := range []string{`{"reasoning":1}`, `{"reasoning":{"experimental":[]}}`, `{"reasoning":{"experimental":{"persistent":true}}}`, `{"tools":{}}`} {
		for _, mode := range []string{"on", "off"} {
			_, err := ApplyResponsesModes([]byte(raw), "inherit", mode)
			require.ErrorAs(t, err, new(*types.InvalidRequestError), raw)
		}
	}
	body := []byte(`{"reasoning":{"effort":"high"},"service_tier":"priority"}`)
	got, err := ApplyResponsesModes(body, "inherit", "off")
	require.NoError(t, err)
	require.Equal(t, body, got)
}

func TestResponsesModes_ReplacePersistentWithExtraParams(t *testing.T) {
	const original = `{"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"tools":[{"type":"clock"},{"type":"function","name":"clock"}]}`
	for _, tc := range []struct{ key, value string }{
		{"reasoning", `{"effort":"low"}`},
		{"reasoning", `null`},
		{"reasoning.experimental", `{"other":true}`},
		{persistentPath, `null`},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			options := &conversion.ConversionOptions{ServiceType: "responses", ExtraParams: map[string]string{tc.key: tc.value}}
			got, err := ApplyChannelExtraParams([]byte(original), options)
			require.NoError(t, err)
			require.JSONEq(t, tc.value, gjson.GetBytes(got, tc.key).Raw)
			require.JSONEq(t, `[{"type":"function","name":"clock"}]`, gjson.GetBytes(got, "tools").Raw)
		})
	}
}

func TestResponsesModes_ReasoningPrecedence(t *testing.T) {
	const persistent = `{"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"tools":[{"type":"clock"}]}`
	for _, tc := range []struct {
		name, effort, want string
		extra              map[string]string
	}{
		{"fixed", "high", "high", nil},
		{"auto", "auto", "", nil},
		{"extra", "inherit", "low", map[string]string{"reasoning.effort": "low"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := &conversion.ConversionOptions{ServiceType: "responses", ReasoningEffort: tc.effort, ExtraParams: tc.extra}
			got, err := ApplyChannelRequestOverrides([]byte(persistent), options, "m")
			require.NoError(t, err)
			require.False(t, gjson.GetBytes(got, persistentPath).Exists())
			require.Empty(t, gjson.GetBytes(got, "tools").Array())
			require.Equal(t, tc.want, gjson.GetBytes(got, "reasoning.effort").Str)
		})
	}
	options := &conversion.ConversionOptions{ServiceType: "responses", ReasoningEffort: "high", ExtraParams: map[string]string{persistentPath + ".deadline": "24h"}}
	got, err := ApplyChannelRequestOverrides([]byte(persistent), options, "m")
	require.NoError(t, err)
	require.JSONEq(t, persistent, string(got))
	options.ExtraParams["reasoning.effort"] = "low"
	_, err = ApplyChannelRequestOverrides([]byte(persistent), options, "m")
	require.ErrorAs(t, err, new(*conversion.OptionsError))
	options.PersistentMode = "on"
	got, err = ApplyChannelRequestOverrides([]byte(persistent), options, "m")
	require.NoError(t, err)
	got, err = ApplyResponsesModes(got, "inherit", options.PersistentMode)
	require.NoError(t, err)
	require.JSONEq(t, persistent, string(got))
}
