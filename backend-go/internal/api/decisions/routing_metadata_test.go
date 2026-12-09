package decisions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestDecisions_PreservesClientFields(t *testing.T) {
	for _, metadata := range []string{
		`{"user_id":"u","session_id":"s","thread_id":"t","client":"example"}`,
		`{"channel_index":0,"purpose":"quick_test","user_id":"u","session_id":"s","thread_id":"t","client":"example"}`,
	} {
		body := []byte(`{"model":"m","state":{"number":9007199254740993},"questions":{},"adapter_field":{"enabled":true},"metadata":` + metadata + `}`)
		forwarded, err := applyModelMapping(body, &config.UpstreamConfig{})
		require.NoError(t, err)
		var payload map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(forwarded, &payload))
		require.JSONEq(t, `{"number":9007199254740993}`, string(payload["state"]))
		require.JSONEq(t, `{"enabled":true}`, string(payload["adapter_field"]))
		if strings.Contains(metadata, "quick_test") {
			require.JSONEq(t, `{"client":"example"}`, string(payload["metadata"]))
		} else {
			require.JSONEq(t, metadata, string(payload["metadata"]))
		}
	}
}

func TestQuickTest_RemovesRoutingMetadataBeforeForwarding(t *testing.T) {
	body := []byte(`{"model":"decision-model","state":{"text":"test"},"questions":{},"metadata":{"channel_index":7,"purpose":"quick_test"}}`)
	forwarded, err := applyModelMapping(body, &config.UpstreamConfig{})
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(forwarded, &payload); err != nil {
		t.Fatal(err)
	}
	if _, exists := payload["metadata"]; exists {
		t.Fatal("网关 metadata 泄漏至上游")
	}
	if payload["model"] != "decision-model" || payload["state"].(map[string]interface{})["text"] != "test" {
		t.Fatal("决策内容发生变化")
	}
}
