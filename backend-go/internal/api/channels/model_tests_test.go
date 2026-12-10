package channels

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func TestSaveModelTest_ValidatesRouteAndPersists(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { cfg.Close() })
	_, err = cfg.AddChannel("messages", config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{Name: "test", BaseURL: "https://example.com", APIKeys: []string{"test-only"}},
	})
	require.NoError(t, err)
	channels, _, err := cfg.GetChannelConfig("messages")
	require.False(t, err != nil || len(channels) == 0, "创建测试渠道失败: %v", err)
	store, err := modelcatalog.OpenTestStore(ctx, filepath.Join(dir, "tests.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, store.Close())
	})
	router := gin.New()
	router.POST("/model-tests", SaveModelTest(store, cfg))
	for _, tc := range []struct {
		protocol string
		status   int
	}{{"chat", 400}, {"messages", 200}} {
		record := modelcatalog.TestRecord{Protocol: tc.protocol, ChannelID: channels[0].ID, Model: "tested-model", Kind: "vision", Status: "passed"}
		data, err := json.Marshal(record)
		require.NoError(t, err)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("POST", "/model-tests", strings.NewReader(string(data))))
		if response.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.protocol, response.Code, response.Body.String())
		}
	}
	records, err := store.List(ctx, "messages")
	require.False(t, err != nil || len(records) != 1 || records[0].Model != "tested-model", "管理接口未保存测试: %+v, %v", records, err)
}

func TestModelRowsWithTests_KeepTestOnlyModelsWithoutInflatingAvailability(t *testing.T) {
	records := []modelcatalog.TestRecord{
		{ChannelID: "a", Model: "shared", Effort: "high", Kind: "vision", Status: "passed"},
		{ChannelID: "b", Model: "shared", Kind: "vision", Status: "failed"},
		{ChannelID: "removed", Model: "hidden", Kind: "vision", Status: "passed"},
	}
	upstreams := make([]config.UpstreamConfig, 2)
	upstreams[0].ID = "a"
	upstreams[1].ID = "b"
	rows := modelRowsWithTests(upstreams, nil, nil, records, time.Now())
	require.False(t, len(rows) != 2, "测试模型应保留，已删除渠道应过滤: %+v", rows)
	for _, row := range rows {
		require.False(t, row.Eligible() != 0 || row.State != "unknown" || len(row.Tests) != 1 || row.Tests[0].ChannelID != row.ChannelID, "测试不能串渠或冒充观测样本: %+v", row)
	}
}
