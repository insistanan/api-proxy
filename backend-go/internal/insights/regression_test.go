package insights

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestWelcomeQueue_AppendsAndRemovesOnlyTheGivenMember(t *testing.T) {
	queue := enqueueWelcome("", "gpt")
	queue = enqueueWelcome(queue, "claude")
	queue = enqueueWelcome(queue, "gemini")
	require.Equal(t, "gpt,claude,gemini", queue)
	require.Equal(t, "gpt,gemini", dequeueWelcome(queue, "claude"))
	require.Equal(t, "claude,gemini", dequeueWelcome(queue, "gpt"))
	require.Equal(t, "", dequeueWelcome("gpt", "gpt"))
	require.Equal(t, "gpt", dequeueWelcome("gpt", "other"))
}

func seedReport(t *testing.T, store *Store, key string) {
	t.Helper()
	seedReviewSession(t, store, key, time.Now().UnixMilli())
	_, err := store.db.Exec(`INSERT INTO review_reports(session_key,task_id,model,channel_name,turns_covered,report_json,created_at) VALUES(?,?,'gpt-5','c',3,'{"overall":"o","strengths":["s"],"items":[]}',?)`, key, "task-"+key, time.Now().UnixMilli())
	require.NoError(t, err)
}

func TestProfile_SingleTableClaimTriggersOnceAndFailureNeedsManualRetry(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.Review.AutoEnabled = true
	calls := 0
	fail := false
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		require.Equal(t, "insights_profile", r.APIType)
		require.Equal(t, "chat", r.Kind)
		calls++
		if fail {
			return TextResult{}, errors.New("画像模型失败")
		}
		return TextResult{Text: "提问画像正文", Model: r.Model}, nil
	}, &settings)
	for i := range 6 {
		seedReport(t, store, fmt.Sprintf("chat:%d", i))
	}
	require.NoError(t, service.runProfileJob(ctx))
	require.Zero(t, calls, "不足 7 份报告不自动生成")

	seedReport(t, store, "chat:6")
	require.NoError(t, service.runProfileJob(ctx))
	require.Equal(t, 1, calls)
	profile, err := store.Profile(ctx)
	require.NoError(t, err)
	require.Equal(t, "completed", profile.Status)
	require.Equal(t, 7, profile.ReportCount)
	require.NoError(t, service.runProfileJob(ctx))
	require.Equal(t, 1, calls, "新增不足 5 份不更新")

	var profileJobs int
	require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM jobs WHERE kind='profile'`).Scan(&profileJobs))
	require.Zero(t, profileJobs)

	for i := 7; i < 12; i++ {
		seedReport(t, store, fmt.Sprintf("chat:%d", i))
	}
	fail = true
	require.Error(t, service.runProfileJob(ctx))
	require.Equal(t, 2, calls)
	require.NoError(t, service.runProfileJob(ctx))
	require.Equal(t, 2, calls, "失败后不自动重试")
	profile, err = store.Profile(ctx)
	require.NoError(t, err)
	require.Equal(t, "failed", profile.Status)

	fail = false
	require.NoError(t, service.QueueProfile(ctx))
	require.NoError(t, service.runProfileJob(ctx))
	require.Equal(t, 3, calls)
	profile, err = store.Profile(ctx)
	require.NoError(t, err)
	require.Equal(t, "completed", profile.Status)
	require.Equal(t, 12, profile.ReportCount)
}

func TestReview_PromptUsesRedactedTurnsOnly(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	var input string
	service, err := NewService(store, func(_ context.Context, r TextRequest) (TextResult, error) {
		input = r.Input
		return TextResult{Text: `{"overall":"目标清晰，沟通顺畅。","context_note":"上下文完整。","strengths":["说明了目标"],"items":[]}`, Model: r.Model}, nil
	}, func(context.Context, string) (ImageResult, error) { return ImageResult{}, errors.New("不画图") },
		func(context.Context) (ModelSelection, error) {
			return ModelSelection{Model: "gpt-5", Kind: "chat"}, nil
		},
		func() config.InsightsSettings { return settings },
		func(text string) string { return strings.ReplaceAll(text, "sk-secret-value", "[已脱敏]") })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	seedReviewSession(t, store, "chat:redact", time.Now().UnixMilli())
	_, err = store.db.Exec(`UPDATE turns SET user_text='密钥是 sk-secret-value，请修复' WHERE session_key='chat:redact' AND turn_no=1`)
	require.NoError(t, err)
	_, err = service.QueueReview(ctx, "chat:redact", "")
	require.NoError(t, err)
	handled, err := service.runNextReview(ctx)
	require.NoError(t, err)
	require.True(t, handled)
	require.NotContains(t, input, "sk-secret-value")
	require.Contains(t, input, "[已脱敏]")
	_, err = store.Report(ctx, "chat:redact")
	require.NoError(t, err)
}

type replySource struct{ failFor string }

func (replySource) ReadBatch(context.Context, ExtractCursor, time.Time) (ExtractBatch, error) {
	return ExtractBatch{}, nil
}

func (s replySource) ReadReply(_ context.Context, requestID string) (string, error) {
	if requestID == s.failFor {
		return "", errors.New("读取回复失败")
	}
	return "最终回复", nil
}

func TestExtractor_OneReplyFailureDoesNotBlockOtherIdleSessions(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	now := time.Now()
	at := now.Add(-4 * time.Hour).UnixMilli()
	requests := []ExtractedRequest{
		{RequestID: "bad", SessionKey: "chat:bad", StartedAt: at, Transcript: requestTranscript("目标一")},
		{RequestID: "good", SessionKey: "chat:good", StartedAt: at + 1, Transcript: requestTranscript("目标二")},
	}
	require.NoError(t, store.ApplyExtractBatch(ctx, requests, ExtractCursor{at + 1, "good"}))
	e := &Extractor{store: store, source: replySource{failFor: "bad"}, enabled: func() bool { return true }}
	err := e.finishIdleSessions(ctx, now)
	require.ErrorContains(t, err, "chat:bad")
	ended := map[string]int64{}
	rows, err := store.db.Query(`SELECT session_key, ended_at FROM sessions`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var key string
		var endedAt int64
		require.NoError(t, rows.Scan(&key, &endedAt))
		ended[key] = endedAt
	}
	require.NoError(t, rows.Err())
	require.Zero(t, ended["chat:bad"])
	require.Equal(t, now.UnixMilli(), ended["chat:good"])
}

func TestSummary_FailedSessionsDoNotStarveOlderCandidates(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) { return TextResult{}, nil }, &settings)
	now := time.Now().Add(-4 * time.Hour).UnixMilli()
	for i := 0; i < 25; i++ {
		key := fmt.Sprintf("chat:s%02d", i)
		seedReviewSession(t, store, key, now-int64(i)*1000)
		if i < 20 {
			jobID := summaryJobID(key, 3, true)
			_, err := store.db.Exec(`INSERT INTO jobs(job_id,kind,target,status,error) VALUES(?,'summary',?,'failed','boom')`, jobID, key)
			require.NoError(t, err)
		}
	}
	require.NoError(t, service.scheduleSummaries(ctx, false))
	var pending int
	if err := store.db.QueryRow(`SELECT count(*) FROM jobs WHERE kind='summary' AND status='pending'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	require.Equal(t, 5, pending)
}

func TestChatImage_SaveFailureUpdatesPlaceholderAndNonePolicyDropsImage(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	_, err := store.db.Exec(`INSERT INTO members(member_key,family,display_name,nickname,top_model,persona) VALUES('gpt','gpt','GPT','卷王','gpt-5','人设')`)
	require.NoError(t, err)
	member, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	imageCalls := 0
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		return TextResult{Text: `{"messages":["正常发言"],"image":{"prompt":"一只猫","caption":"配文"}}`}, nil
	}, &settings)
	service.image = func(context.Context, string) (ImageResult, error) {
		imageCalls++
		return ImageResult{MIME: "image/png", Data: []byte("png")}, nil
	}
	round := ChatRound{ID: "round-1"}
	_, err = store.db.Exec(`INSERT INTO chat_rounds(round_id,trigger,status,started_at) VALUES('round-1','manual','running',1)`)
	require.NoError(t, err)
	// policy=none 时忽略多余 image 字段，保留文本，不生图。
	count, err := service.speak(ctx, round, member, map[string]string{"gpt": "卷王"}, chatCue{situation: "opening", mode: "work", maxBubbles: 3})
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Zero(t, imageCalls)

	// 生图成功后落库失败，占位必须改成 system 失败提示，不能永久停留在 drawing。
	_, err = store.db.Exec(`CREATE TRIGGER fail_media BEFORE INSERT ON media BEGIN SELECT RAISE(ABORT, 'media write failed'); END`)
	require.NoError(t, err)
	err = service.drawChatImage(ctx, round, member, speechImage{Prompt: "一只猫", Caption: "配文"})
	require.ErrorContains(t, err, "media write failed")
	var drawing int
	require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM chat_messages WHERE kind='drawing'`).Scan(&drawing))
	require.Zero(t, drawing)
	var content string
	require.NoError(t, store.db.QueryRow(`SELECT content FROM chat_messages WHERE kind='system' ORDER BY id DESC LIMIT 1`).Scan(&content))
	require.Contains(t, content, "的图没画出来")
}
