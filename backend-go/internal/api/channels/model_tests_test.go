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
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func TestSaveModelTest_ValidatesRouteAndPersists(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cfg.Close() })
	_, err = cfg.AddChannel("messages", config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{Name: "test", BaseURL: "https://example.com", APIKeys: []string{"test-only"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	channels, _, err := cfg.GetChannelConfig("messages")
	if err != nil || len(channels) == 0 {
		t.Fatalf("创建测试渠道失败: %v", err)
	}
	store, err := modelcatalog.OpenTestStore(ctx, filepath.Join(dir, "tests.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	router := gin.New()
	router.POST("/model-tests", SaveModelTest(store, cfg))
	for _, tc := range []struct {
		protocol string
		status   int
	}{{"chat", 400}, {"messages", 200}} {
		record := modelcatalog.TestRecord{Protocol: tc.protocol, ChannelID: channels[0].ID, Model: "tested-model", Kind: "vision", Status: "passed"}
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("POST", "/model-tests", strings.NewReader(string(data))))
		if response.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.protocol, response.Code, response.Body.String())
		}
	}
	records, err := store.List(ctx, "messages")
	if err != nil || len(records) != 1 || records[0].Model != "tested-model" {
		t.Fatalf("管理接口未保存测试: %+v, %v", records, err)
	}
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
	if len(rows) != 2 {
		t.Fatalf("测试模型应保留，已删除渠道应过滤: %+v", rows)
	}
	for _, row := range rows {
		if row.Eligible() != 0 || row.State != "unknown" || len(row.Tests) != 1 || row.Tests[0].ChannelID != row.ChannelID {
			t.Fatalf("测试不能串渠或冒充观测样本: %+v", row)
		}
	}
}
