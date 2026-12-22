package llmgate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestEmbedding_RejectionPreservesHTTPStatus(t *testing.T) {
	cfg, sch := newGateTestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"error":{"code":"insufficient_quota","message":"private detail"}}`)
	}))
	defer server.Close()
	channel, err := cfg.AddChannel("embeddings", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
		Name: "test", BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"test-key"},
	}})
	require.NoError(t, err)
	caller := Caller{CfgManager: cfg, ChannelScheduler: sch, EnvConfig: config.DefaultEnvConfig()}
	_, err = caller.Embed(t.Context(), channel.ID, "test-model", 0, []string{"甲"})
	require.ErrorContains(t, err, "HTTP 429")
	require.NotContains(t, err.Error(), "private detail")
	attempts := sch.GetChannelLogStore(scheduler.ChannelKindEmbeddings).Get(0)
	require.Len(t, attempts, 1)
	require.Equal(t, "quota", attempts[0].ErrorType)
	require.Equal(t, http.StatusTooManyRequests, attempts[0].StatusCode)
	require.NotContains(t, attempts[0].ErrorMessage, "private detail")
}

// 测试上游故意乱序返回合成向量，验证通过实际渠道选择与协议发送后仍对应每个输入。
func TestEmbeddingChannelAndOrder(t *testing.T) {
	cfg, sch := newGateTestEnv(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/embeddings", r.URL.Path)
		var req struct {
			Model string
			Input []string
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			return
		}
		assert.Equal(t, []string{"甲", "乙"}, req.Input)
		fmt.Fprint(w, `{"model":"test-model","data":[{"index":1,"embedding":[2,3]},{"index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":2}}`)
	}))
	defer up.Close()
	channel, err := cfg.AddChannel("embeddings", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "test", BaseURL: up.URL, ServiceType: "openai", APIKeys: []string{"test-key"}}})
	require.NoError(t, err)
	caller := Caller{CfgManager: cfg, ChannelScheduler: sch, EnvConfig: config.DefaultEnvConfig()}
	vecs, err := caller.Embed(context.Background(), channel.ID, "test-model", 0, []string{"甲", "乙"})
	require.NoError(t, err)
	require.Equal(t, [][]float32{{1, 2}, {2, 3}}, vecs)
	_, err = caller.Embed(context.Background(), channel.ID, "other", 0, []string{"甲", "乙"})
	require.ErrorContains(t, err, "不一致")
}
