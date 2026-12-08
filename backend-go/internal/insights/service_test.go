package insights

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func testService(t *testing.T, store *Store, text TextCaller, settings *config.InsightsSettings) *Service {
	t.Helper()
	service, err := NewService(store, text, func(context.Context, string) (ImageResult, error) {
		return ImageResult{}, errors.New("生图不可用")
	}, func(context.Context) (ModelSelection, error) {
		return ModelSelection{Model: "gpt-5", Kind: "chat"}, nil
	}, func() config.InsightsSettings { return *settings }, func(text string) string { return text })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })
	return service
}
func seedReviewSession(t *testing.T, store *Store, key string, at int64) {
	t.Helper()
	_, err := store.db.Exec(`INSERT INTO sessions(session_key,title,top_model,member_key,user_turns,first_at,last_at,ended_at) VALUES(?,'修复分页','gpt-5','gpt',3,?,?,?)`, key, at, at, at)
	require.NoError(t, err)
	_, err = store.db.Exec(`INSERT INTO session_models(session_key,kind,channel_id,resolved_model,requested_model,success) VALUES(?,'chat','test-channel','gpt-5','gpt-5',1)`, key)
	require.NoError(t, err)
	for i, text := range []string{"修复分页并保留筛选条件", "验收：切换页面不能丢失搜索条件", "继续"} {
		_, err = store.db.Exec(`INSERT INTO turns(session_key,turn_no,user_text,assistant_text) VALUES(?,?,?,'已完成')`, key, i+1, text)
		require.NoError(t, err)
	}
}
func TestReviews_PersistSuccessKeepOldReportOnFailureAndCancelByID(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	calls := 0
	fail := false
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		calls++
		require.Equal(t, "insights_review", r.APIType)
		require.NotContains(t, r.Input, "filtered")
		if fail {
			return TextResult{}, errors.New("上游不可用")
		}
		return TextResult{Text: `{"overall":"目标和验收清楚，继续指令也有明确上下文。","context_note":"分页已修复，保留搜索条件。","strengths":["明确了验收"],"items":[]}`, Model: r.Model, ChannelName: "历史渠道"}, nil
	}, &settings)
	seedReviewSession(t, store, "chat:s", time.Now().UnixMilli())
	task, err := service.QueueReview(ctx, "chat:s", "")
	require.NoError(t, err)
	_, err = service.QueueReview(ctx, "chat:s", "")
	require.ErrorIs(t, err, ErrConflict)
	handled, err := service.runNextReview(ctx)
	require.NoError(t, err)
	require.True(t, handled)
	report, err := store.Report(ctx, "chat:s")
	require.NoError(t, err)
	require.Equal(t, task.ID, report.TaskID)
	require.Equal(t, 3, report.TurnsCovered)
	fail = true
	_, err = service.QueueReview(ctx, "chat:s", "")
	require.ErrorIs(t, err, ErrConflict)
	seedReviewSession(t, store, "chat:failed", time.Now().UnixMilli())
	second, err := service.QueueReview(ctx, "chat:failed", "")
	require.NoError(t, err)
	_, err = service.runNextReview(ctx)
	require.NoError(t, err)
	kept, err := store.Report(ctx, "chat:s")
	require.NoError(t, err)
	require.Equal(t, report, kept)
	tasks, err := store.ReviewTasks(ctx)
	require.NoError(t, err)
	foundFailed := false
	for _, item := range tasks {
		if item.ID == second.ID {
			foundFailed = true
			require.Equal(t, "failed", item.Status)
			require.Contains(t, item.Error, "上游不可用")
		}
	}
	require.True(t, foundFailed)
	settings.Review.Model = "default-model"
	third, err := service.QueueReview(ctx, "chat:failed", "explicit-model")
	require.NoError(t, err)
	require.Equal(t, "explicit-model", third.Model)
	require.NoError(t, service.CancelReview(ctx, third.ID))
	handled, err = service.runNextReview(ctx)
	require.NoError(t, err)
	require.False(t, handled)
	require.Equal(t, 2, calls)
}
func TestReviews_CancelKeepsClearBlockedUntilCallExits(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	started, release := make(chan struct{}), make(chan struct{})
	service := testService(t, store, func(callCtx context.Context, _ TextRequest) (TextResult, error) {
		close(started)
		<-release
		return TextResult{}, callCtx.Err()
	}, &settings)
	seedReviewSession(t, store, "chat:cancel", time.Now().UnixMilli())
	task, err := service.QueueReview(ctx, "chat:cancel", "")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { _, err := service.runNextReview(ctx); done <- err }()
	<-started
	require.NoError(t, service.CancelReview(ctx, task.ID))
	running, err := store.ReviewTasks(ctx)
	require.NoError(t, err)
	require.Equal(t, "running", running[0].Status)
	require.True(t, running[0].Cancelling)
	require.ErrorIs(t, store.ClearMaterials(ctx, "清空素材"), ErrBusy)
	close(release)
	require.NoError(t, <-done)
	tasks, err := store.ReviewTasks(ctx)
	require.NoError(t, err)
	require.Equal(t, "cancelled", tasks[0].Status)
	require.NoError(t, store.ClearMaterials(ctx, "清空素材"))
}

func TestJobs_ClearedPendingWorkCannotCallModel(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		t.Fatal("清空后的任务不能调用模型")
		return TextResult{}, nil
	}, &settings)
	seedReviewSession(t, store, "chat:s", time.Now().UnixMilli())
	_, err := service.QueueReview(ctx, "chat:s", "")
	require.NoError(t, err)
	_, err = store.enqueueJob(ctx, "pending-summary", "summary", "chat:s")
	require.NoError(t, err)
	require.NoError(t, store.ClearMaterials(ctx, "清空素材"))
	handled, err := service.runNextReview(ctx)
	require.NoError(t, err)
	require.False(t, handled)
	require.NoError(t, service.runChatJob(ctx, "summary", service.generateSummary))
}
func TestService_RestartInterruptsPendingPaidWork(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	ctx := context.Background()
	for _, statement := range []string{`INSERT INTO review_tasks(task_id,status) VALUES('review','pending')`, `INSERT INTO jobs(job_id,kind,status) VALUES('job','summary','pending')`, `INSERT INTO chat_rounds(round_id,status) VALUES('round','running')`, `INSERT INTO profile(singleton,status) VALUES(1,'pending')`} {
		_, err := store.db.Exec(statement)
		require.NoError(t, err)
	}
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		t.Fatal("不得重放")
		return TextResult{}, nil
	}, &settings)
	for _, table := range []string{"review_tasks", "jobs", "chat_rounds", "profile"} {
		var status string
		require.NoError(t, store.db.QueryRow(`SELECT status FROM `+table).Scan(&status))
		require.Equal(t, "interrupted", status)
	}
	handled, err := service.runNextReview(ctx)
	require.NoError(t, err)
	require.False(t, handled)
}
func TestChat_DiariesPersonaBudgetAndPartialImageFailure(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	settings.GroupChat.DailyCallLimit = 4
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		switch r.APIType {
		case "insights_summary":
			require.NotContains(t, r.Input, `"toolNames"`)
			require.NotContains(t, r.Input, `"context"`)
			return TextResult{Text: `{"goal":"修复分页","progress":"已完成","stuck":"","roasts":[{"quote":"不存在的原话","turn":99,"why":"无依据"}],"praises":[{"quote":"修复分页","turn":1,"why":"目标具体"}],"mood":"轻松","outcome":"done"}`, Model: r.Model}, nil
		case "insights_persona":
			var input map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(r.Input), &input))
			require.JSONEq(t, `"龙王"`, string(input["nickname"]))
			require.NotContains(t, input, "model")
			require.NotContains(t, input, "family")
			require.NotContains(t, input, "display_name")
			require.Equal(t, "gpt-5", r.Model, "不向人设介绍型号，但调用仍使用成员自己的模型")
			return TextResult{Text: "你是龙王，嘴上说不在意，被夸时却忍不住多聊两句。", Model: r.Model}, nil
		case "insights_chat":
			require.Contains(t, r.System, "你的人设")
			require.NotContains(t, r.Input, `"persona"`)
			return TextResult{Text: `{"messages":["这回验收写得很清楚，收工！"],"image":{"prompt":"小机器人收好工具","caption":"收工"}}`, Model: r.Model}, nil
		default:
			t.Fatalf("意外调用: %s", r.APIType)
			return TextResult{}, nil
		}
	}, &settings)
	service.random = func() float64 { return 0.9 }
	now := time.Now()
	for _, key := range []string{"chat:a", "chat:b", "chat:c"} {
		seedReviewSession(t, store, key, now.Add(-4*time.Hour).UnixMilli())
	}
	require.NoError(t, service.syncMembers(ctx))
	require.NoError(t, service.scheduleSummaries(ctx, true))
	for range 3 {
		require.NoError(t, service.runChatJob(ctx, "summary", service.generateSummary))
	}
	summaries, err := store.memberSummaries(ctx, "gpt", 5)
	require.NoError(t, err)
	require.Len(t, summaries, 3)
	require.Empty(t, summaries[0].Content.Roasts)
	require.Len(t, summaries[0].Content.Praises, 1)
	require.NoError(t, service.schedulePersonas(ctx))
	require.NoError(t, service.runChatJob(ctx, "persona", service.generatePersona))
	members, err := store.Members(ctx)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.NotEmpty(t, members[0].Persona)
	// 凑足配图阈值，验证生图失败保留文本且不标记掉线。
	for range 20 {
		_, err = store.insertMessage(ctx, "", "text", "gpt", "历史消息", "")
		require.NoError(t, err)
	}
	_, err = store.db.Exec(`INSERT INTO members(member_key,family,top_model,persona,joined_at) VALUES('gemini','gemini','gemini-pro','人设',1)`)
	require.NoError(t, err)
	round, err := service.QueueRound(ctx)
	require.NoError(t, err)
	state, err := store.chatSchedule(ctx)
	require.NoError(t, err)
	require.NoError(t, service.runRound(ctx, state, now.UnixMilli(), true))
	var status, roundError, offline string
	var calls int
	require.NoError(t, store.db.QueryRow(`SELECT status,calls,error FROM chat_rounds WHERE round_id=?`, round.ID).Scan(&status, &calls, &roundError))
	require.Equal(t, "completed", status)
	require.Equal(t, 4, calls)
	require.Contains(t, roundError, "生图不可用")
	require.NoError(t, store.db.QueryRow(`SELECT offline_reason FROM members WHERE member_key='gpt'`).Scan(&offline))
	require.Empty(t, offline)
	messages, err := store.Messages(ctx, MessageQuery{Limit: 100}, now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, strings.Contains(messages[len(messages)-1].Content, "图没画出来"))
	_, err = service.QueueRound(ctx)
	require.ErrorIs(t, err, ErrDailyLimit)
	require.NoError(t, store.ClearChat(ctx, "清空群聊"))
	usage, err := store.Status(ctx, time.Now())
	require.NoError(t, err)
	require.Equal(t, 4, usage.Today.ChatCalls)
}
func TestSummary_WaitsForIdleAndThenRecordsOnlyOnce(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	calls := 0
	service := testService(t, store, func(_ context.Context, request TextRequest) (TextResult, error) {
		calls++
		if calls == 1 {
			require.Contains(t, request.Input, `"ended":true`)
			require.Contains(t, request.Input, "最终回复")
		}
		return TextResult{Text: `{"goal":"修复分页","progress":"进展","stuck":"","roasts":[],"praises":[],"mood":"轻松","outcome":"done"}`}, nil
	}, &settings)
	seedReviewSession(t, store, "chat:final", time.Now().Add(-4*time.Hour).UnixMilli())
	_, err := store.db.Exec(`UPDATE sessions SET ended_at=0 WHERE session_key='chat:final'`)
	require.NoError(t, err)
	require.NoError(t, service.scheduleSummaries(ctx, false))
	require.NoError(t, service.runChatJob(ctx, "summary", service.generateSummary))
	_, err = store.db.Exec(`UPDATE sessions SET ended_at=? WHERE session_key='chat:final'`, time.Now().UnixMilli())
	require.NoError(t, err)
	_, err = store.db.Exec(`UPDATE turns SET assistant_text='最终回复' WHERE session_key='chat:final' AND turn_no=3`)
	require.NoError(t, err)
	require.NoError(t, service.scheduleSummaries(ctx, false))
	require.NoError(t, service.runChatJob(ctx, "summary", service.generateSummary))
	require.NoError(t, service.scheduleSummaries(ctx, false))
	require.NoError(t, service.runChatJob(ctx, "summary", service.generateSummary))
	require.Equal(t, 1, calls)
}

func TestReview_MultiBatchMergeKeepsItemsAndUpdatesProgress(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	batchCalls, mergeCalls := 0, 0
	service := testService(t, store, func(_ context.Context, request TextRequest) (TextResult, error) {
		if strings.HasPrefix(request.Input, "[") {
			mergeCalls++
			require.NotContains(t, request.Input, `"items"`)
			return TextResult{Text: `{"overall":"合并评价","strengths":[]}`, Model: "gpt-5"}, nil
		}
		batchCalls++
		if batchCalls == 2 {
			require.Contains(t, request.Input, `"context_note":"上一批进展"`)
		}
		return TextResult{Text: `{"overall":"本批评价","context_note":"上一批进展","strengths":[],"items":[]}`, Model: "gpt-5"}, nil
	}, &settings)
	seedReviewSession(t, store, "chat:long", time.Now().UnixMilli())
	_, err := store.db.Exec(`UPDATE turns SET user_text=? WHERE session_key='chat:long'`, strings.Repeat("很长的主人原话", 3000))
	require.NoError(t, err)
	task, err := service.QueueReview(ctx, "chat:long", "")
	require.NoError(t, err)
	_, err = service.runNextReview(ctx)
	require.NoError(t, err)
	report, err := store.Report(ctx, "chat:long")
	require.NoError(t, err)
	require.Equal(t, "合并评价", report.Content.Overall)
	require.Equal(t, 3, batchCalls)
	require.Equal(t, 1, mergeCalls)
	tasks, err := store.ReviewTasks(ctx)
	require.NoError(t, err)
	require.Equal(t, task.ID, tasks[0].ID)
	require.Equal(t, "completed", tasks[0].Status)
	require.Equal(t, tasks[0].Total, tasks[0].Done)
}

func TestOutput_QuotedBracesFencesAndStrictFields(t *testing.T) {
	for _, tc := range []struct {
		text string
		ok   bool
	}{
		{"```json\n{\"value\":\"括号 } 与 \\\" 引号\"}\n```", true},
		{`{"value":"ok","unknown":1}`, false},
		{`{"value":"unfinished"`, false},
		{`[]`, false},
		{`解释文字 {"value":"ok"}`, false},
		{`{"value":"ok"} 后记`, false},
		{`{"value":"one"} {"value":"two"}`, false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			var output struct {
				Value string `json:"value"`
			}
			err := ParseOutput(tc.text, &output)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
	var content ReviewContent
	require.NoError(t, json.Unmarshal([]byte(`{"overall":"明确","strengths":[],"items":[{"turn":1,"original":"伪造","problem":"问题","improved":"改写","reason":"原因","category":"goal","severity":"low"}]}`), &content))
	require.Error(t, validateReview(content, []Turn{{Number: 1, UserText: "实际原文"}}))
}

func TestSummary_NormalizesNullQuotesAndEnforcesThreeItemLimit(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	responses := []string{
		`{"goal":"改排版","progress":"已调好","stuck":"","roasts":null,"praises":null,"mood":"顺手","outcome":"done"}`,
		`{"goal":"改排版","progress":"已调好","stuck":"","roasts":[{"quote":"修复分页","turn":1,"why":"一"},{"quote":"修复分页","turn":1,"why":"二"},{"quote":"修复分页","turn":1,"why":"三"},{"quote":"修复分页","turn":1,"why":"四"}],"praises":[],"mood":"顺手","outcome":"done"}`,
	}
	index := 0
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		text := responses[index]
		index++
		return TextResult{Text: text, Model: r.Model}, nil
	}, &settings)
	past := time.Now().Add(-4 * time.Hour).UnixMilli()
	seedReviewSession(t, store, "chat:null", past)
	seedReviewSession(t, store, "chat:four", past)
	require.NoError(t, service.generateSummary(ctx, Job{Target: "chat:null"}))
	summaries, err := store.memberSummaries(ctx, "gpt", 5)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.NotNil(t, summaries[0].Content.Roasts)
	require.Empty(t, summaries[0].Content.Roasts)
	err = service.generateSummary(ctx, Job{Target: "chat:four"})
	require.ErrorContains(t, err, "超过 3 条")
}

func TestPersona_IncludesPeersAndPreservesSavedNickname(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	_, err := store.db.Exec(`INSERT INTO members(member_key,family,display_name,nickname,top_model,persona,joined_at) VALUES('gpt','gpt','GPT','自定昵称','gpt-5','你是自定昵称，爱接话。',1),('gemini','gemini','Gemini','咕咕嘎嘎','gemini-pro','',0)`)
	require.NoError(t, err)
	settings := config.DefaultInsightsSettings()
	var captured map[string]json.RawMessage
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		require.NoError(t, json.Unmarshal([]byte(r.Input), &captured))
		return TextResult{Text: "你是咕咕嘎嘎，慢热但热心，爱顺着大家的话茬接个轻松玩笑。", Model: r.Model}, nil
	}, &settings)
	gpt, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	require.Equal(t, "自定昵称", gpt.Nickname)
	require.Equal(t, "你是自定昵称，爱接话。", gpt.Persona)
	require.NoError(t, service.generatePersona(ctx, Job{Target: "gemini"}))
	require.Contains(t, string(captured["others"]), "自定昵称")
}
