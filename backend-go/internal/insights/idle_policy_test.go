package insights

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

func TestSummary_OnlyIdleUnanalysedSessionsAreScheduled(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		t.Fatal("调度不能调用模型")
		return TextResult{}, nil
	}, &settings)
	for _, key := range []string{"active", "idle", "finished"} {
		seedReviewSession(t, store, key, time.Now().Add(-4*time.Hour).UnixMilli())
	}
	_, err := store.db.Exec(`UPDATE sessions SET last_at=?,ended_at=0 WHERE session_key='active'`, time.Now().UnixMilli())
	require.NoError(t, err)
	_, err = store.db.Exec(`INSERT INTO summaries(session_key,member_key,status,turns_covered) VALUES('finished','gpt','completed',1)`)
	require.NoError(t, err)
	require.NoError(t, service.scheduleSummaries(ctx, false))
	var count int
	require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM jobs`).Scan(&count))
	require.Equal(t, 1, count)
	job, err := store.claimJob(ctx, "summary")
	require.NoError(t, err)
	require.Equal(t, "idle", job.Target)
}

func TestSummary_QueuedActiveSessionDoesNotBlockIdleSession(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	seedReviewSession(t, store, "active", time.Now().UnixMilli())
	seedReviewSession(t, store, "idle", time.Now().Add(-4*time.Hour).UnixMilli())
	_, err := store.enqueueJob(ctx, "a", "summary", "active")
	require.NoError(t, err)
	_, err = store.enqueueJob(ctx, "b", "summary", "idle")
	require.NoError(t, err)
	job, err := store.claimJob(ctx, "summary")
	require.NoError(t, err)
	require.Equal(t, "idle", job.Target)
}

func TestChat_SingleMemberCannotStartRound(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	_, err := store.db.Exec(`INSERT INTO members(member_key,persona) VALUES('gpt','龙王')`)
	require.NoError(t, err)
	_, err = store.enqueueRound(ctx, "manual", 60, time.Now())
	require.ErrorIs(t, err, ErrInvalidInput)
}

func TestBackgroundBusy_DoesNotConsumeUsage(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		return TextResult{}, upstreamcontrol.ErrBackgroundBusy
	}, &settings)
	_, err := service.text(ctx, TextRequest{APIType: "insights_summary"})
	require.ErrorIs(t, err, upstreamcontrol.ErrBackgroundBusy)
	_, err = store.db.Exec(`INSERT INTO chat_rounds(round_id,status) VALUES('round','running')`)
	require.NoError(t, err)
	_, err = service.speak(ctx, ChatRound{ID: "round"}, Member{Key: "grok", TopModel: "grok-4"}, map[string]string{}, chatCue{situation: "opening", mode: "work", maxBubbles: 1})
	require.ErrorIs(t, err, upstreamcontrol.ErrBackgroundBusy)
	service.image = func(context.Context, string) (ImageResult, error) {
		return ImageResult{}, upstreamcontrol.ErrBackgroundBusy
	}
	err = service.drawChatImage(ctx, ChatRound{ID: "round"}, Member{Key: "grok", DisplayName: "Grok"}, speechImage{Prompt: "小猫", Caption: "猫"})
	require.ErrorIs(t, err, upstreamcontrol.ErrBackgroundBusy)
	var chats, background, calls int
	require.NoError(t, store.db.QueryRow(`SELECT COALESCE(sum(chat_calls),0),COALESCE(sum(background_calls),0) FROM daily_usage`).Scan(&chats, &background))
	require.NoError(t, store.db.QueryRow(`SELECT calls FROM chat_rounds WHERE round_id='round'`).Scan(&calls))
	require.Zero(t, chats)
	require.Zero(t, background)
	require.Zero(t, calls)
}

func TestReview_DefaultUsesSessionModelInsteadOfGlobalModel(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.Review.Model = "gpt-5"
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		t.Fatal("入队不调用模型")
		return TextResult{}, nil
	}, &settings)
	seedReviewSession(t, store, "grok-session", time.Now().Add(-4*time.Hour).UnixMilli())
	_, err := store.db.Exec(`UPDATE sessions SET top_model='grok-4',member_key='grok' WHERE session_key='grok-session'`)
	require.NoError(t, err)
	task, err := service.QueueReview(ctx, "grok-session", "")
	require.NoError(t, err)
	require.Equal(t, "grok-4", task.Model)
}

func TestChat_FailedPartnerDoesNotCauseRepeatedMonologue(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	gptCalls := 0
	service := testService(t, store, func(_ context.Context, request TextRequest) (TextResult, error) {
		if request.Model == "grok-4" {
			return TextResult{}, fmt.Errorf("Grok 渠道不可用")
		}
		require.Equal(t, "gpt-5", request.Model)
		gptCalls++
		return TextResult{Text: `{"messages":["等大家回来再聊。"],"image":null}`}, nil
	}, &settings)
	_, err := store.db.Exec(`INSERT INTO members(member_key,family,top_model,persona) VALUES('gpt','gpt','gpt-5','龙王'),('grok','grok','grok-4','小G娘')`)
	require.NoError(t, err)
	for range 3 {
		_, err := service.QueueRound(ctx)
		require.NoError(t, err)
		_, err = service.QueueRound(ctx)
		require.ErrorIs(t, err, ErrConflict)
		require.NoError(t, service.runRound(ctx, chatSchedule{}, 0, false))
	}
	require.Equal(t, 1, gptCalls, "其他成员无法接话时，龙王不能连续自说自话")
}
