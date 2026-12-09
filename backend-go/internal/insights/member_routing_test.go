package insights

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestMemberRouting_MigratesPersistsAndSurvivesSync(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "insights.db")
	db := openTestDB(t, path)
	_, err := db.Exec(`CREATE TABLE members(member_key TEXT PRIMARY KEY,persona TEXT NOT NULL DEFAULT '',top_model TEXT NOT NULL DEFAULT '');
		INSERT INTO members VALUES('gpt','原人设','gpt-old')`)
	require.NoError(t, err)
	store := openTestStore(t, path)
	member, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	require.Equal(t, MemberRouting{}, member.Routing)
	settings := config.DefaultInsightsSettings()
	service := testService(t, store, func(context.Context, TextRequest) (TextResult, error) {
		return TextResult{}, errors.New("unexpected model call")
	}, &settings)
	route := MemberRouting{Protocol: "responses", PoolID: "pool", ChannelID: "stable", Model: "manual-model"}
	require.NoError(t, service.UpdateMember(ctx, "gpt", MemberEdit{Persona: "原人设", Routing: &route}))
	seedReviewSession(t, store, "source", time.Now().UnixMilli())
	require.NoError(t, service.syncMembers(ctx))
	// 旧客户端仅编辑资料，不得抹除新客户端保存的路由。
	require.NoError(t, service.UpdateMember(ctx, "gpt", MemberEdit{Nickname: "新昵称", Persona: "原人设"}))
	reopened := openTestStore(t, path)
	member, err = reopened.member(ctx, "gpt")
	require.NoError(t, err)
	require.Equal(t, route, member.Routing)
	require.Equal(t, "gpt-5", member.TopModel)
	require.Equal(t, "新昵称", member.Nickname)
	require.Zero(t, member.PersonaUpdatedAt, "仅改路由不应使进行中的人设任务冲突")
	require.NoError(t, service.UpdateMember(ctx, "gpt", MemberEdit{Persona: "原人设", Routing: &MemberRouting{}}))
	member, err = reopened.member(ctx, "gpt")
	require.NoError(t, err)
	require.Equal(t, MemberRouting{}, member.Routing)
}

func TestMemberRouting_AllMemberTextTasksCarrySavedOverride(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	_, err := store.db.Exec(`INSERT INTO members(member_key,persona,top_model) VALUES('gpt','原人设','gpt-old')`)
	require.NoError(t, err)
	settings := config.DefaultInsightsSettings()
	route := MemberRouting{Protocol: "chat", PoolID: "pool", Model: "manual"}
	stop := errors.New("stop before paid call")
	seen := []string{}
	service := testService(t, store, func(_ context.Context, r TextRequest) (TextResult, error) {
		require.Equal(t, route, r.Routing)
		seen = append(seen, r.APIType)
		return TextResult{}, stop
	}, &settings)
	require.NoError(t, service.UpdateMember(ctx, "gpt", MemberEdit{Persona: "原人设", Routing: &route}))
	require.ErrorIs(t, service.generatePersona(ctx, Job{Target: "gpt"}), stop)
	require.ErrorIs(t, service.generateAvatar(ctx, Job{Target: "gpt"}), stop)
	member, err := store.member(ctx, "gpt")
	require.NoError(t, err)
	_, err = store.db.Exec(`INSERT INTO chat_rounds(round_id,status) VALUES('routing-test','running')`)
	require.NoError(t, err)
	_, err = service.speak(ctx, ChatRound{ID: "routing-test"}, member, map[string]string{}, chatCue{})
	require.ErrorIs(t, err, stop)
	require.Equal(t, []string{"insights_persona", "insights_avatar", "insights_chat"}, seen)
}
