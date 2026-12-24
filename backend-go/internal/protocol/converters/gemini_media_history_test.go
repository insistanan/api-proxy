package converters

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/types"
)

func geminiMediaRequest(t *testing.T, part string) *types.GeminiRequest {
	t.Helper()
	var request types.GeminiRequest
	raw := `{"generationConfig":{"maxOutputTokens":4096},"contents":[{"role":"user","parts":[{"text":"read"},` + part + `]}]}`
	require.NoError(t, json.Unmarshal([]byte(raw), &request))
	return &request
}

func TestGeminiPDFAndAudioHistoryMedia(t *testing.T) {
	pdf := `{"inlineData":{"mimeType":"application/pdf","data":"JVBER"}}`
	pdfURL := `{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.test/a.pdf"}}`
	wav := `{"inlineData":{"mimeType":"audio/wav","data":"UklGRg=="}}`
	ogg := `{"inlineData":{"mimeType":"audio/ogg","data":"T2dn"}}`

	chat := func(part string) (string, error) {
		out, err := ConvertGeminiRequestToUpstream(geminiMediaRequest(t, part), "m", "openai", nil)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(out)
		return string(raw), err
	}
	claude := func(part string) (string, error) {
		out, err := ConvertGeminiRequestToUpstream(geminiMediaRequest(t, part), "m", "claude", nil)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(out)
		return string(raw), err
	}
	responses := func(part string) (string, error) {
		out, err := ConvertGeminiRequestToUpstream(geminiMediaRequest(t, part), "m", "responses", nil)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(out)
		return string(raw), err
	}

	raw, err := chat(pdf)
	require.NoError(t, err)
	require.Equal(t, "data:application/pdf;base64,JVBER", gjson.Get(raw, `messages.0.content.#(type=="file").file.file_data`).String(), raw)
	raw, err = chat(wav)
	require.NoError(t, err)
	require.Equal(t, "wav", gjson.Get(raw, `messages.0.content.#(type=="input_audio").input_audio.format`).String(), raw)
	require.Equal(t, "UklGRg==", gjson.Get(raw, `messages.0.content.#(type=="input_audio").input_audio.data`).String(), raw)

	raw, err = claude(pdf)
	require.NoError(t, err)
	require.Equal(t, "base64", gjson.Get(raw, `messages.0.content.#(type=="document").source.type`).String(), raw)
	raw, err = claude(pdfURL)
	require.NoError(t, err)
	require.Equal(t, "https://example.test/a.pdf", gjson.Get(raw, `messages.0.content.#(type=="document").source.url`).String(), raw)

	raw, err = responses(pdfURL)
	require.NoError(t, err)
	require.Equal(t, "https://example.test/a.pdf", gjson.Get(raw, `input.0.content.#(type=="input_file").file_url`).String(), raw)
	raw, err = responses(pdf)
	require.NoError(t, err)
	require.Equal(t, "data:application/pdf;base64,JVBER", gjson.Get(raw, `input.0.content.#(type=="input_file").file_data`).String(), raw)

	_, err = chat(pdfURL)
	require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
	_, err = chat(ogg)
	require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
	_, err = claude(wav)
	require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
	_, err = responses(wav)
	require.True(t, types.IsUnsupportedProtocol(err), "%v", err)
}
