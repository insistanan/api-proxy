package images

import (
	"encoding/json"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func TestQuickTest_RemovesRoutingMetadataWithoutOtherOverrides(t *testing.T) {
	body := []byte(`{"model":"image-model","prompt":"test","metadata":{"channel_index":7,"purpose":"quick_test"}}`)
	forwarded, _, err := applyImagesModelMapping("application/json", body, &config.UpstreamConfig{})
	require.NoError(t, err)
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(forwarded, &payload))
	if _, exists := payload["metadata"]; exists {
		t.Fatal("未配置覆盖项时网关 metadata 泄漏至上游")
	}
	require.False(t, payload["model"] != "image-model" || payload["prompt"] != "test", "生图内容发生变化")
}
