package config

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannelDTOJSONContract(t *testing.T) {
	upstream := UpstreamConfig{UpstreamIdentity: UpstreamIdentity{
		ID: "stable-id", Name: "test", ServiceType: "openai", APIKeys: []string{"secret"},
		DisabledAPIKeys: []string{"disabled"},
	}}
	dto := ChannelToDTO(&upstream, 3)
	encoded, err := json.Marshal(dto)
	require.NoError(t, err)

	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &fields))
	for _, name := range []string{
		"id", "name", "serviceType", "apiKeys", "disabledApiKeys", "reasoningOutputMode",
		"reasoningEffort", "latency", "index",
	} {
		require.Contains(t, fields, name)
	}
	require.NotContains(t, fields, "kind", "kind is optional outside the shared vision endpoint")
	require.JSONEq(t, `["secret"]`, string(fields["apiKeys"]))
	require.JSONEq(t, `["disabled"]`, string(fields["disabledApiKeys"]))
	require.JSONEq(t, `"preserve"`, string(fields["reasoningOutputMode"]))
	require.JSONEq(t, `"inherit"`, string(fields["reasoningEffort"]))
	require.JSONEq(t, `null`, string(fields["latency"]))

	dto.Kind = "messages"
	encoded, err = json.Marshal(dto)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(encoded, &fields))
	require.JSONEq(t, `"messages"`, string(fields["kind"]))

	upstream.BuiltinProvider = "managed"
	managed, err := json.Marshal(ChannelToDTO(&upstream, 3))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(managed, &fields))
	require.JSONEq(t, `[]`, string(fields["apiKeys"]))
}
