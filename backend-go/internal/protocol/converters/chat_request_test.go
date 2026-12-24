package converters

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/protocol/types"
)

func TestDecodeChatRequest_ReusesPayloadWithEscapedJSON(t *testing.T) {
	body := []byte(`{"model":"demo","messages":[{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"a\":\"b:c\"}"}}]}],"extension\\" : {"name":"x"}}`)
	request, err := DecodeChatRequest(body)
	require.NoError(t, err)
	require.NotNil(t, request.Payload)
}

func TestDecodeChatRequest_PreserveEnvelopeTypes(t *testing.T) {
	for _, body := range []string{
		`{"model":"demo","stream":true,"max_tokens":0,"temperature":0,"stop":["last"]}`,
		`{"model":"demo","stream":null,"tools":[],"messages":[],"extension":9007199254740993}`,
		`{"model":1}`, `{"model":"demo"} {}`, `{"stream":"false"}`, `{"tools":{}}`,
		`{"messages":[{"tool_calls":[{"function":{"arguments":{}}}]}]}`,
		`{"messages":[{"role":false}]}`, `{"tools":[{"function":{"name":2}}]}`,
		`{"max_tokens":1.2}`, `{"stop":"x"}`, `{"top_p":false}`, `{"parallel_tool_calls":1}`,
		`{"Stream":"true"}`, `{"model":1,"model":"valid"}`, `{"messages":[{"ROLE":true}]}`,
		`{"messages":[{"role" :1,"\u0072ole":"user"}]}`, `{"messages":[{"content":{"value":1e900}}]}`,
		`{"tools":[{"function":{"parameters":{"limit":1e900}}}]}`, `{"extension":1e900}`,
	} {
		var typed types.OpenAIRequest
		wasValid := json.Unmarshal([]byte(body), &typed) == nil
		_, err := DecodeChatRequest([]byte(body))
		require.Equal(t, wasValid, err == nil, body)
	}
}
