package insights

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	domain "insistanan/api-proxy/internal/insights"
)

type emptySource struct{}

func (emptySource) ReadBatch(_ context.Context, cursor domain.ExtractCursor, _ time.Time) (domain.ExtractBatch, error) {
	return domain.ExtractBatch{Next: cursor}, nil
}

func (emptySource) ReadReply(context.Context, string) (string, error) { return "", nil }

// registerForTest 用空日志源的抽取器和不会调用模型的服务装配完整路由。
func registerForTest(t *testing.T, group *gin.RouterGroup, manager *config.ConfigManager, store *domain.Store, settings config.InsightsSettings) {
	t.Helper()
	extractor, err := domain.StartExtractor(store, emptySource{}, func() bool { return false })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, extractor.Close()) })
	service, err := domain.NewService(store, func(context.Context, domain.TextRequest) (domain.TextResult, error) {
		t.Error("HTTP 层测试不应调用模型")
		return domain.TextResult{}, errors.New("unexpected model call")
	}, func(context.Context, string) (domain.ImageResult, error) {
		return domain.ImageResult{}, errors.New("unused")
	}, func(context.Context) (domain.ModelSelection, error) {
		return domain.ModelSelection{Model: "gpt-5", Kind: "chat"}, nil
	}, func() config.InsightsSettings { return settings }, func(s string) string { return s })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	Register(group, manager, store, extractor, service)
}
