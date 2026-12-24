package proxycore

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/protocol/converters"
)

func TestConversationObservation_CachedChatMatchesOriginalNumbers(t *testing.T) {
	c := createProxyTestContext(httptest.NewRecorder())
	body := []byte(`{"model":"demo","system":{"value":1.20e2},"messages":[{"role":"user","content":[{"type":"text","text":"hello","extra":9007199254740993,"offset":1.0}]}]}`)
	identity, transcript, images, err := parseConversationObservation(c, "chat", body)
	require.NoError(t, err)
	request, err := converters.DecodeChatRequest(body)
	require.NoError(t, err)
	require.NotNil(t, request.Payload)
	c.State.ParsedBodyMap = request.Payload
	c.State.ParsedBodyBytes = body
	gotID, gotTranscript, gotImages, err := parseConversationObservation(c, "chat", body)
	require.NoError(t, err)
	require.Equal(t, identity, gotID)
	require.Equal(t, transcript, gotTranscript)
	require.Equal(t, images, gotImages)
}
