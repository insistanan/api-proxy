package providers

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/config"
)

func TestMessagesOutputFormatMapsToGeminiResponseSchema(t *testing.T) {
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "gemini", BaseURL: "https://example.test"}}
	build := func(t *testing.T, format string) ([]byte, error) {
		input := RequestInput{Ctx: context.Background(), Body: []byte(`{"model":"m","max_tokens":2048,"messages":[{"role":"user","content":"hi"}],"output_config":{"format":` + format + `}}`)}
		outcome, err := (&GeminiProvider{}).BuildRequest(input, upstream, "key")
		if err != nil {
			return nil, err
		}
		return io.ReadAll(outcome.Request.Body)
	}

	body, err := build(t, `{"type":"json_schema","schema":{"type":"object","properties":{"n":{"type":"integer"}}}}`)
	require.NoError(t, err)
	require.Equal(t, "application/json", gjson.GetBytes(body, "generationConfig.responseMimeType").String())
	require.Equal(t, "integer", gjson.GetBytes(body, "generationConfig.responseJsonSchema.properties.n.type").String())

	_, err = build(t, `{"type":"json_schema"}`)
	require.Error(t, err)
	_, err = build(t, `{"type":"future","schema":{}}`)
	require.Error(t, err)
}
