package insights

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/tokenusage"
)

func TestReview_MarksOldReportWhenLocalBranchChanges(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		return TextResult{Text: `{"overall":"目标清楚","strengths":[],"items":[]}`, Model: "gpt-5"}, nil
	}, &settings)
	now := time.Now()
	local := LocalSession{Key: "native", Revision: "one", ID: "id", Client: "codex", Updated: now.UnixMilli(), Models: []string{"gpt-5"}, Transcript: requestTranscript("修复")}
	require.NoError(t, store.applyLocalSession(ctx, local, now))
	_, err := service.QueueReview(ctx, "local:native", "")
	require.NoError(t, err)
	_, err = service.runNextReview(ctx)
	require.NoError(t, err)
	detail, err := store.Session(ctx, "local:native", false)
	require.NoError(t, err)
	require.True(t, detail.Session.HasReport)
	require.False(t, detail.Session.ReportStale)
	local.Revision = "unrelated-db-change"
	require.NoError(t, store.applyLocalSession(ctx, local, now))
	detail, err = store.Session(ctx, "local:native", false)
	require.NoError(t, err)
	require.False(t, detail.Session.ReportStale)
	local.Revision = "new-branch"
	local.Transcript = requestTranscript("调整方案")
	require.NoError(t, store.applyLocalSession(ctx, local, now))
	detail, err = store.Session(ctx, "local:native", false)
	require.NoError(t, err)
	require.True(t, detail.Session.HasReport, "旧报告应保留供查看")
	require.True(t, detail.Session.ReportStale, "轮数不变的分支更新也应提示报告过期")
	_, err = service.QueueReview(ctx, "local:native", "")
	require.NoError(t, err)
	_, err = service.runNextReview(ctx)
	require.NoError(t, err)
	detail, err = store.Session(ctx, "local:native", false)
	require.NoError(t, err)
	require.False(t, detail.Session.ReportStale)
}

func TestReviewBatch_CountsEncodedEvidenceAndRejectsOversizedSingleTurn(t *testing.T) {
	turns := []Turn{}
	for i := 0; i < 8; i++ {
		turns = append(turns, Turn{Number: i + 1, UserText: "请验证", Context: []ContextEvent{{Role: "tool", Kind: "tool_result", Text: strings.Repeat("\"\n", 3000), CallID: strings.Repeat("调用", 1000)}}})
	}
	batches, err := batchTurns(turns)
	require.NoError(t, err)
	require.Greater(t, len(batches), 1)
	for _, batch := range batches {
		encoded, err := json.Marshal(promptTurns(batch))
		require.NoError(t, err)
		require.LessOrEqual(t, tokenusage.EstimateTokens(string(encoded)), 24000)
	}
	_, err = batchTurns([]Turn{{Number: 9, UserText: strings.Repeat("超长输入", 30000)}})
	require.ErrorContains(t, err, "第 9 轮超过分析输入上限")
}
