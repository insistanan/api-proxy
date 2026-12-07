package insights

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestAutomation_ReviewThresholdAndNoRetryAfterFailure(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		t.Fatal("调度不能调用模型")
		return TextResult{}, nil
	}, &settings)
	for _, key := range []string{"eligible", "short", "ongoing", "subagent"} {
		seedReviewSession(t, store, key, time.Now().Add(-4*time.Hour).UnixMilli())
	}
	_, err := store.db.Exec(`UPDATE sessions SET user_turns=5 WHERE session_key<>'short'`)
	require.NoError(t, err)
	_, err = store.db.Exec(`UPDATE sessions SET ended_at=0 WHERE session_key='ongoing'`)
	require.NoError(t, err)
	_, err = store.db.Exec(`UPDATE sessions SET subagent=1 WHERE session_key='subagent'`)
	require.NoError(t, err)
	require.NoError(t, service.scheduleReviews(ctx))
	tasks, err := store.ReviewTasks(ctx)
	require.NoError(t, err)
	require.Empty(t, tasks)
	settings.Review.AutoEnabled = true
	require.NoError(t, service.scheduleReviews(ctx))
	tasks, err = store.ReviewTasks(ctx)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, "eligible", tasks[0].SessionKey)
	_, err = store.db.Exec(`UPDATE review_tasks SET status='failed'`)
	require.NoError(t, err)
	require.NoError(t, service.scheduleReviews(ctx))
	tasks, err = store.ReviewTasks(ctx)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, "failed", tasks[0].Status)
}
