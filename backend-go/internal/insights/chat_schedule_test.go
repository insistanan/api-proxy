package insights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestChatSchedule_JitterAndActiveInterval(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		active  bool
		random  float64
		minutes int
	}{{false, 0, 21}, {false, 0.5, 30}, {false, 1, 39}, {true, 0, 7}, {true, 0.5, 10}, {true, 1, 13}} {
		require.InDelta(t, now.Add(time.Duration(tc.minutes)*time.Minute).UnixMilli(), nextRoundAt(now, 30, tc.active, tc.random), 1)
	}
	members := []Member{{Key: "gpt"}, {Key: "claude"}, {Key: "gemini"}}
	picked := selectParticipants(members, 2, "gpt", "claude", func() float64 { return 0 })
	require.Equal(t, "claude", picked[0].Key)
	require.Len(t, picked, 2)
	require.NotEqual(t, picked[0].Key, picked[1].Key)
	require.NotEqual(t, "gpt", selectParticipants(members, 2, "gpt", "", func() float64 { return 0 })[0].Key)
	require.Len(t, planRound(members, "", "", func() float64 { return 0.1 }), 3)
	require.Len(t, planRound(members, "", "", func() float64 { return 0.9 }), 2)
}

func TestChatSchedule_OnlySpeaksWhenDueAndHasReason(t *testing.T) {
	for _, tc := range []struct {
		name   string
		active bool
		rounds int
		future bool
		fresh  bool
		timed  bool
		want   int
	}{
		{name: "no-new-material", timed: true},
		{name: "active", active: true, timed: true, want: 2},
		{name: "active-six-rounds", active: true, rounds: 6, timed: true},
		{name: "next-round-in-future", active: true, future: true, timed: true},
		{name: "new-summary", fresh: true, timed: true, want: 2},
		{name: "timed-disabled", active: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			settings := config.DefaultInsightsSettings()
			settings.GroupChat.Enabled = true
			settings.GroupChat.TimedSpeech = tc.timed
			calls := 0
			service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
				calls++
				return TextResult{Text: `{"messages":["今天收工。"],"image":null}`}, nil
			}, &settings)
			service.random = func() float64 { return 0.9 }
			_, err := store.db.Exec(`INSERT INTO members(member_key,family,top_model,persona,joined_at) VALUES('gpt','gpt','gpt-5','你是龙王',1),('gemini','gemini','gemini-pro','你是咕咕',1)`)
			require.NoError(t, err)
			activeUntil, nextAt := int64(0), int64(0)
			if tc.active {
				activeUntil = time.Now().Add(time.Hour).UnixMilli()
			}
			if tc.future {
				nextAt = time.Now().Add(time.Hour).UnixMilli()
			}
			for key, value := range map[string]string{"chat_enabled": "1", "chat_active_until": fmt.Sprint(activeUntil), "chat_active_rounds": fmt.Sprint(tc.rounds), "chat_next_round_at": fmt.Sprint(nextAt)} {
				_, err = store.db.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
				require.NoError(t, err)
			}
			if tc.fresh {
				content, _ := json.Marshal(SummaryContent{Goal: "完成工作", Roasts: []SummaryQuote{}, Praises: []SummaryQuote{}})
				_, err = store.db.Exec(`INSERT INTO summaries(session_key,member_key,summary_json,status,updated_at) VALUES('chat:past','gpt',?,'completed',1)`, string(content))
				require.NoError(t, err)
			}
			require.NoError(t, service.runChatJobs(ctx))
			require.NoError(t, service.runChatSpeech(ctx))
			require.Equal(t, tc.want, calls)
			// 已消耗的新素材不会在非活跃期继续引起发言。
			require.NoError(t, service.runChatJobs(ctx))
			require.NoError(t, service.runChatSpeech(ctx))
			require.Equal(t, tc.want, calls)
		})
	}
}

func TestChat_SpeechFailureRetryAndImageThresholds(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	calls := 0
	service := testService(t, store, func(_ context.Context, request TextRequest) (TextResult, error) {
		calls++
		if calls == 1 {
			return TextResult{}, errors.New("test offline")
		}
		var input struct {
			ImagePolicy string `json:"imagePolicy"`
		}
		require.NoError(t, json.Unmarshal([]byte(request.Input), &input))
		expected := map[int]string{2: "none", 3: "none", 4: "optional", 5: "optional", 6: "encouraged"}
		require.Equal(t, expected[calls], input.ImagePolicy)
		return TextResult{Text: `{"messages":["回来继续干活。"],"image":null}`}, nil
	}, &settings)
	_, err := store.db.Exec(`INSERT INTO members(member_key,family,top_model,persona,joined_at) VALUES('gpt','gpt','gpt-5','你是卷王',1)`)
	require.NoError(t, err)
	round := ChatRound{ID: "direct"}
	_, err = store.db.Exec(`INSERT INTO chat_rounds(round_id,status) VALUES('direct','running')`)
	require.NoError(t, err)
	member, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	_, err = service.speak(ctx, round, member, map[string]string{"gpt": "龙王"}, chatCue{situation: "opening", mode: "work", maxBubbles: 1})
	require.ErrorContains(t, err, "test offline")
	for _, target := range []int{0, 19, 20, 79, 80} {
		var count int
		require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM chat_messages WHERE kind='text'`).Scan(&count))
		for count < target {
			_, err = store.insertMessage(ctx, "", "text", "gpt", "之前的消息", "")
			require.NoError(t, err)
			count++
		}
		_, err = service.speak(ctx, round, member, map[string]string{"gpt": "龙王"}, chatCue{situation: "reply", mode: "work", maxBubbles: 1})
		require.NoError(t, err)
	}
	member, err = store.member(ctx, "gpt")
	require.NoError(t, err)
	require.Empty(t, member.OfflineReason)
	require.Equal(t, 6, calls)
}

func TestChat_FinishRoundFailureDoesNotAdvanceAndHidesRawErrorFromChatLines(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	var seenInputs []string
	fail := true
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		seenInputs = append(seenInputs, r.Input)
		require.Equal(t, "high", r.ReasoningEffort)
		require.Equal(t, 2048, r.MaxTokens)
		if fail {
			return TextResult{}, errors.New("原始上游 JSON 解析报错不应暴露到聊天正文")
		}
		return TextResult{Text: "今天难得清净\n喝杯茶歇会儿"}, nil
	}, &settings)
	service.random = func() float64 { return 0.9 }
	_, err := store.db.Exec(`INSERT INTO members(member_key,family,nickname,top_model,persona,joined_at) VALUES('gpt','gpt','龙王','gpt-5','人设A',1),('gemini','gemini','咕咕嘎嘎','gemini-pro','人设B',1)`)
	require.NoError(t, err)
	_, err = service.QueueRound(ctx)
	require.NoError(t, err)
	state := chatSchedule{Enabled: true, ActiveUntil: time.Now().Add(time.Hour).UnixMilli(), ActiveRounds: 2, SummaryAt: 100}
	require.NoError(t, service.runRound(ctx, state, 500, true))

	afterFail, err := store.chatSchedule(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(0), afterFail.SummaryAt, "全员失败时不得推进 chat_summary_at")
	require.Equal(t, 0, afterFail.ActiveRounds, "全员失败时不得消耗活跃期轮次")
	messages, err := store.Messages(ctx, MessageQuery{Limit: 20}, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.NotEmpty(t, messages)
	for _, msg := range messages {
		require.NotContains(t, msg.Content, "原始上游")
		require.Contains(t, msg.Content, "原因可在成员资料里查看")
	}
	member, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	require.Contains(t, member.OfflineReason, "原始上游")

	// 下一轮恢复后，掉线系统消息不得进入 chatLines 上下文，纯文本多行应拆为两条气泡。
	fail = false
	_, err = service.QueueRound(ctx)
	require.NoError(t, err)
	require.NoError(t, service.runRound(ctx, state, 500, true))
	require.GreaterOrEqual(t, len(seenInputs), 3)
	for _, input := range seenInputs[2:] {
		require.NotContains(t, input, "掉线了")
		require.Contains(t, input, `"members"`)
	}
	afterOK, err := store.chatSchedule(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(500), afterOK.SummaryAt)
	require.Equal(t, 3, afterOK.ActiveRounds)
	var textCount int
	require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM chat_messages WHERE kind='text'`).Scan(&textCount))
	require.Equal(t, 4, textCount)
}

func TestChat_FreeModeOmitsDiariesAndInvalidImageOnlyDropsImage(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	settings.GroupChat.Enabled = true
	var captured map[string]any
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		require.NoError(t, json.Unmarshal([]byte(r.Input), &captured))
		return TextResult{Text: `{"messages":["文字照常发出去"],"image":{"prompt":"","caption":"超过三十个字的一段无效配文一二三四五六七八九十一二三四五六七八九十"}}`}, nil
	}, &settings)
	_, err := store.db.Exec(`INSERT INTO members(member_key,family,nickname,top_model,persona,joined_at) VALUES('gpt','gpt','龙王','gpt-5','人设',1),('gemini','gemini','咕咕嘎嘎','gemini-pro','人设',1)`)
	require.NoError(t, err)
	for range 20 {
		_, err = store.insertMessage(ctx, "", "text", "gemini", "消息", "")
		require.NoError(t, err)
	}
	member, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	_, err = store.db.Exec(`INSERT INTO chat_rounds(round_id,status) VALUES('r-free','running')`)
	require.NoError(t, err)
	count, err := service.speak(ctx, ChatRound{ID: "r-free"}, member, map[string]string{"gpt": "龙王", "gemini": "咕咕嘎嘎"}, chatCue{situation: "opening", mode: "free", topic: "猜猜主人这会儿在干嘛", maxBubbles: 2})
	require.ErrorContains(t, err, "已跳过配图")
	require.Equal(t, 1, count)
	require.NotContains(t, captured, "diaries")
	require.Equal(t, "free", captured["mode"])
	require.Equal(t, "猜猜主人这会儿在干嘛", captured["topic"])
	require.Equal(t, []any{"咕咕嘎嘎"}, captured["members"])
}
