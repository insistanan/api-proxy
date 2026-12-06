package converters

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/conversion"
)

func TestApplyChannelExtraParamsOverridesAndNests(t *testing.T) {
	source := &conversion.ConversionOptions{Name: "c", ExtraParams: map[string]string{
		"temperature":                          "0.2",
		"chat_template_kwargs.enable_thinking": "false",
		"seed":                                 "42",
		"user":                                 `"123"`,
	}}
	body := []byte(`{"model":"m","temperature":1.0,"user":"client","messages":[{"role":"user","content":"hi"}]}`)
	got, err := ApplyChannelExtraParams(body, source)
	require.NoError(t, err)
	require.Equal(t, 0.2, gjson.GetBytes(got, "temperature").Float(), "渠道值覆盖客户端同名字段")
	require.Equal(t, int64(42), gjson.GetBytes(got, "seed").Int())
	require.True(t, gjson.GetBytes(got, "chat_template_kwargs.enable_thinking").Exists())
	require.False(t, gjson.GetBytes(got, "chat_template_kwargs.enable_thinking").Bool())
	require.Equal(t, "123", gjson.GetBytes(got, "user").String())
	require.Equal(t, "hi", gjson.GetBytes(got, "messages.0.content").String(), "其余字段不变")
	require.Equal(t, 1.0, gjson.GetBytes(body, "temperature").Float(), "不修改入参")
}

func TestApplyChannelExtraParamsNoopAndErrors(t *testing.T) {
	body := []byte(`{"model":"m"}`)
	got, err := ApplyChannelExtraParams(body, &conversion.ConversionOptions{})
	require.NoError(t, err)
	require.Equal(t, body, got)

	_, err = ApplyChannelExtraParams([]byte(`[1]`), &conversion.ConversionOptions{ExtraParams: map[string]string{"seed": "1"}})
	require.Error(t, err)
	_, err = ApplyChannelExtraParams(body, &conversion.ConversionOptions{ExtraParams: map[string]string{"model": "x"}})
	require.Error(t, err, "保留字段不能在发送阶段绕过校验")
}
