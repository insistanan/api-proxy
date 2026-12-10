package embeddings

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func TestEmbeddings_NormalRequestPreservesClientMetadata(t *testing.T) {
	body := []byte(`{"model":"m","input":"test","metadata":{"user_id":"u","session_id":"s","thread_id":"t","client":"example"}}`)
	forwarded, err := nativeJSON.RewriteBody(body, &config.UpstreamConfig{})
	require.NoError(t, err)
	var original, actual map[string]interface{}
	require.NoError(t, json.Unmarshal(body, &original))
	require.NoError(t, json.Unmarshal(forwarded, &actual))
	require.True(t, reflect.DeepEqual(original, actual), "普通请求的客户端字段发生变化: %s", forwarded)
}

func TestQuickTest_RemovesRoutingMetadataBeforeForwarding(t *testing.T) {
	for _, metadata := range []string{
		`{"channel_index":7,"purpose":"quick_test"}`,
		`{"channel_index":7,"purpose":"quick_test","client":"example"}`,
		`{"channel_index":7,"purpose":"quick_test","user_id":"s","session_id":"s","thread_id":"t"}`,
		`{"channel_index":7,"purpose":"quick_test","user_id":"s","session_id":"s","thread_id":"t","client":"example"}`,
	} {
		body := []byte(`{"model":"embedding-model","input":["test"],"metadata":` + metadata + `}`)
		forwarded, err := nativeJSON.RewriteBody(body, &config.UpstreamConfig{})
		require.NoError(t, err)
		var payload map[string]interface{}
		require.NoError(t, json.Unmarshal(forwarded, &payload))
		require.False(t, payload["model"] != "embedding-model" || len(payload["input"].([]interface{})) != 1, "请求内容发生变化")
		if raw, exists := payload["metadata"]; exists {
			values := raw.(map[string]interface{})
			require.False(t, len(values) != 1 || values["client"] != "example", "错误的上游 metadata: %v", values)
		} else if strings.Contains(metadata, `"client"`) {
			t.Fatal("客户端 metadata 丢失")
		}
	}
}

func BenchmarkRewriteEmbeddingsPayload(b *testing.B) {
	body := []byte("{\"model\":\"local-embedding\",\"input\":[\"first input\",\"second input\"],\"encoding_format\":\"float\",\"metadata\":{\"purpose\":\"quick_test\",\"channel_index\":0,\"session_id\":\"fixture\"}}")
	upstream := &config.UpstreamConfig{}
	upstream.EmbeddingsDimensions = 128
	for b.Loop() {
		if _, err := nativeJSON.RewriteBody(body, upstream); err != nil {
			b.Fatal(err)
		}
	}
}
