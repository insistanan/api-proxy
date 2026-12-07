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
)

type localFixture struct {
	extractionFixture
	local LocalSession
}

func (f localFixture) ReadLocal(ctx context.Context, revisions map[string]string, visit func(LocalSession) error) error {
	if revisions[f.local.Key] == f.local.Revision {
		return nil
	}
	return visit(f.local)
}

func TestLocalHistory_SyncsWithLogsDisabledAndReplacesChangedBranch(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	now := time.Now()
	local := LocalSession{Key: "native", Revision: "one", ID: "session", Client: "codex", Title: "修复", Updated: now.Add(-4 * time.Hour).UnixMilli(), Models: []string{"gpt-5"}, Transcript: BuildTranscript([]Message{
		{Role: "system", Blocks: []Block{{Kind: "text", Text: "仓库规则"}}},
		{Role: "user", Blocks: []Block{{Kind: "image"}}},
		{Role: "assistant", Model: "gpt-5", Blocks: []Block{{Kind: "tool_call", Name: "shell", CallID: "call", Text: "go test ./..."}}},
		{Role: "tool", Blocks: []Block{{Kind: "tool_result", CallID: "call", Text: "FAIL", Error: true}}},
		{Role: "assistant", Blocks: []Block{{Kind: "text", Text: "失败原因已定位"}}},
	})}
	e := &Extractor{store: store, source: localFixture{local: local}, enabled: func() bool { return false }}
	e.run(ctx, now)
	require.Empty(t, e.Status().LastError)
	require.True(t, e.Status().LocalHistoryEnabled)
	detail, err := store.Session(ctx, "local:native", false)
	require.NoError(t, err)
	require.Len(t, detail.Turns, 1)
	require.Contains(t, detail.Turns[0].UserText, "图片内容未提供")
	require.Len(t, detail.Turns[0].Context, 4)
	require.Equal(t, "tool", detail.Turns[0].Context[2].Role)
	require.True(t, detail.Turns[0].Context[2].Error)
	require.Equal(t, "call", detail.Turns[0].Context[2].CallID)
	require.Positive(t, detail.Session.EndedAt)
	require.Equal(t, []string{"gpt-5"}, detail.Session.Models)
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) { return TextResult{}, nil }, &settings)
	require.NoError(t, service.syncMembers(ctx))
	var memberModel string
	require.NoError(t, store.db.QueryRow(`SELECT top_model FROM members WHERE member_key='gpt'`).Scan(&memberModel))
	require.Equal(t, "gpt-5", memberModel, "本地历史可提供成员模型，人设就绪后才显示在群聊里")
	ended := detail.Session.EndedAt
	local.Revision = "two"
	local.Transcript = BuildTranscript([]Message{{Role: "user", Blocks: []Block{{Kind: "text", Text: "新分支"}}}})
	require.NoError(t, store.applyLocalSession(ctx, local, now.Add(time.Minute)))
	detail, err = store.Session(ctx, "local:native", false)
	require.NoError(t, err)
	require.Len(t, detail.Turns, 1)
	require.Equal(t, "新分支", detail.Turns[0].UserText)
	require.Equal(t, ended, detail.Session.EndedAt, "共享数据库变化不能反复触发已结束会话的日记")
	require.NoError(t, store.ClearMaterials(ctx, "清空素材"))
	e.source = localFixture{local: local}
	e.run(ctx, now)
	page, err := store.Sessions(ctx, SessionQuery{})
	require.NoError(t, err)
	require.Empty(t, page.Sessions, "清空后不能重新收录未变化的本地历史")
}

func TestLocalSummary_RefreshesChangedEvidenceButIgnoresUnrelatedDatabaseRevision(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	now := time.Now()
	local := LocalSession{Key: "native", Revision: "one", ID: "id", Client: "opencode", Title: "修复", Updated: now.Add(-4 * time.Hour).UnixMilli(), Models: []string{"gpt-5"}, Transcript: requestTranscript("修复", "验收", "继续")}
	require.NoError(t, store.applyLocalSession(ctx, local, now))
	settings := config.DefaultInsightsSettings()
	calls := 0
	service := testService(t, store, func(_ context.Context, request TextRequest) (TextResult, error) {
		calls++
		if calls == 2 {
			require.Contains(t, request.Input, "最终验证通过")
			require.Contains(t, request.Input, `"previous":{"goal":""`)
		}
		return TextResult{Text: `{"goal":"修复","progress":"验证","stuck":"","roasts":[],"praises":[],"mood":"轻松","outcome":"done"}`}, nil
	}, &settings)
	for _, revision := range []string{"one", "other-session-changed", "final-result"} {
		local.Revision = revision
		if revision == "final-result" {
			local.Transcript.Turns[2].AssistantText = "最终验证通过"
		}
		require.NoError(t, store.applyLocalSession(ctx, local, now))
		require.NoError(t, service.scheduleSummaries(ctx, true))
		require.NoError(t, service.runChatJob(ctx, "summary", service.generateSummary))
	}
	require.Equal(t, 2, calls)
}

func TestLocalHistory_MatchesGatewayIDInBothArrivalOrders(t *testing.T) {
	for _, localFirst := range []bool{false, true} {
		t.Run(map[bool]string{true: "local-first", false: "gateway-first"}[localFirst], func(t *testing.T) {
			ctx := context.Background()
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			now := time.Now()
			local := LocalSession{Key: "native", Revision: "one", ID: "id", Client: "codex", Title: "本地", Updated: now.UnixMilli(), Models: []string{"gpt-5"}, Transcript: requestTranscript("完整本地历史")}
			request := ExtractedRequest{SessionKey: "responses:id", RequestID: "request", ConversationID: "id", ClientFamily: "codex", StartedAt: now.UnixMilli(), Transcript: requestTranscript("裁剪日志"), Models: []ModelObservation{{Kind: "responses", ChannelID: "channel", ResolvedModel: "gpt-5.1", RequestedModel: "gpt", Success: true}}}
			if localFirst {
				require.NoError(t, store.applyLocalSession(ctx, local, now))
			}
			require.NoError(t, store.ApplyExtractBatch(ctx, []ExtractedRequest{request}, ExtractCursor{request.StartedAt, request.RequestID}))
			if !localFirst {
				require.NoError(t, store.applyLocalSession(ctx, local, now))
			}
			page, err := store.Sessions(ctx, SessionQuery{})
			require.NoError(t, err)
			require.Len(t, page.Sessions, 1)
			detail, err := store.Session(ctx, page.Sessions[0].Key, false)
			require.NoError(t, err)
			require.Equal(t, "完整本地历史", detail.Turns[0].UserText)
			require.Equal(t, "gpt-5.1", detail.Session.TopModel)
			require.ElementsMatch(t, []string{"gpt-5", "gpt-5.1"}, detail.Session.Models)
		})
	}
}

func TestReview_ContextIsRedactedAndLaterEvidenceCanRemoveCandidate(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	settings := config.DefaultInsightsSettings()
	seedReviewSession(t, store, "chat:audit", time.Now().UnixMilli())
	task, err := store.EnqueueReview(ctx, "chat:audit", "gpt-5", "manual")
	require.NoError(t, err)
	_, err = store.claimReview(ctx)
	require.NoError(t, err)
	service := testService(t, store, func(_ context.Context, request TextRequest) (TextResult, error) {
		require.Contains(t, request.Input, "go test")
		require.Contains(t, request.Input, "PASS")
		return TextResult{Text: `{"keep":[]}`}, nil
	}, &settings)
	items := []ReviewItem{{Turn: 1, Original: "修复", Problem: "未验收"}}
	batches := [][]Turn{{{Number: 1, UserText: "修复"}}, {{Number: 2, UserText: "验收已完成", Context: []ContextEvent{{Role: "assistant", Kind: "tool_call", Text: "go test"}, {Role: "tool", Kind: "tool_result", Text: "PASS"}}}}}
	kept, err := service.auditReviewItems(ctx, task, items, batches)
	require.NoError(t, err)
	require.Empty(t, kept)
	service.redact = func(text string) string { return strings.ReplaceAll(text, "secret", "[redacted]") }
	turns := service.redactTurns([]Turn{{Context: []ContextEvent{{Role: "tool", Kind: "tool_result", Text: "secret", Name: "secret", CallID: "secret"}}}})
	data, err := json.Marshal(promptTurns(turns))
	require.NoError(t, err)
	require.NotContains(t, string(data), "secret")
	require.Contains(t, string(data), "[redacted]")
}
