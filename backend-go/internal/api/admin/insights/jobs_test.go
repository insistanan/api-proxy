package insights

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	domain "insistanan/api-proxy/internal/insights"
)

func TestJobs_AcceptedResponsesContainJSONAndRoundRejectsDisabled(t *testing.T) {
	ctx := context.Background()
	store, err := domain.Open(ctx, filepath.Join(t.TempDir(), "insights.db"))
	require.NoError(t, err)
	defer store.Close()
	request := domain.ExtractedRequest{SessionKey: "chat:one", RequestID: "one", StartedAt: 1, Transcript: domain.BuildTranscript([]domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "主人输入"}}}}), Models: []domain.ModelObservation{{Kind: "chat", ChannelID: "test", ResolvedModel: "gpt-5", RequestedModel: "gpt-5", Success: true}}}
	require.NoError(t, store.ApplyExtractBatch(ctx, []domain.ExtractedRequest{request}, domain.ExtractCursor{StartedAt: 1, RequestID: "one"}))
	router := gin.New()
	registerForTest(t, router.Group("/api"), nil, store, config.DefaultInsightsSettings())
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/insights/reviews", strings.NewReader(`{"sessionKey":"chat:one"}`)))
	require.Equal(t, http.StatusAccepted, response.Code, response.Body.String())
	require.True(t, json.Valid(response.Body.Bytes()))
	require.Contains(t, response.Body.String(), `"status":"pending"`)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/insights/chat/rounds", nil))
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Contains(t, response.Body.String(), "请先启用群聊")
}
