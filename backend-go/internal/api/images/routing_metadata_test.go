package images

import (
	"encoding/json"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
)

func TestQuickTest_RemovesRoutingMetadataWithoutOtherOverrides(t *testing.T) {
	body := []byte(`{"model":"image-model","prompt":"test","metadata":{"channel_index":7,"purpose":"quick_test"}}`)
	forwarded, _, err := applyImagesModelMapping("application/json", body, &config.UpstreamConfig{})
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(forwarded, &payload); err != nil {
		t.Fatal(err)
	}
	if _, exists := payload["metadata"]; exists {
		t.Fatal("未配置覆盖项时网关 metadata 泄漏至上游")
	}
	if payload["model"] != "image-model" || payload["prompt"] != "test" {
		t.Fatal("生图内容发生变化")
	}
}
