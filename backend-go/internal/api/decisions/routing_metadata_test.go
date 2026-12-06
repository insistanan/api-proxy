package decisions

import (
	"encoding/json"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
)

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
