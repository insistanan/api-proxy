package embeddings

import (
	"encoding/json"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
)

func TestQuickTest_RemovesRoutingMetadataBeforeForwarding(t *testing.T) {
	for _, metadata := range []string{`{"channel_index":7,"purpose":"quick_test"}`, `{"channel_index":7,"purpose":"quick_test","client":"example"}`} {
		body := []byte(`{"model":"embedding-model","input":["test"],"metadata":` + metadata + `}`)
		forwarded, err := rewriteEmbeddingsPayload(body, &config.UpstreamConfig{})
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]interface{}
		if err := json.Unmarshal(forwarded, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["model"] != "embedding-model" || len(payload["input"].([]interface{})) != 1 {
			t.Fatal("请求内容发生变化")
		}
		if raw, exists := payload["metadata"]; exists {
			values := raw.(map[string]interface{})
			if len(values) != 1 || values["client"] != "example" {
				t.Fatalf("错误的上游 metadata: %v", values)
			}
		} else if strings.Contains(metadata, `"client"`) {
			t.Fatal("客户端 metadata 丢失")
		}
	}
}
