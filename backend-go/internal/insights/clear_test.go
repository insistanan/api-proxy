package insights

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func seedClearData(t *testing.T, store *Store) {
	t.Helper()
	_, err := store.db.Exec(`
		INSERT INTO sessions(session_key) VALUES ('session');
		INSERT INTO local_revisions(local_key, revision, session_key) VALUES ('local-1', 'rev-1', 'session');
		INSERT INTO session_models(session_key, kind, channel_id, resolved_model, requested_model) VALUES ('session', 'chat', 'c', 'm', 'alias');
		INSERT INTO turns(session_key, turn_no) VALUES ('session', 1);
		INSERT INTO review_tasks(task_id, status) VALUES ('review', 'completed');
		INSERT INTO review_reports(session_key) VALUES ('session');
		INSERT INTO profile(singleton) VALUES (1);
		INSERT INTO members(member_key, persona, persona_summary_count) VALUES ('member', '人设', 8);
		INSERT INTO summaries(session_key) VALUES ('session');
		INSERT INTO chat_rounds(round_id, status) VALUES ('round', 'completed');
		INSERT INTO chat_messages(round_id, content) VALUES ('round', '群聊消息');
		INSERT INTO media(media_id, data) VALUES ('media', X'0102');
		INSERT INTO daily_usage(day, chat_calls, background_calls) VALUES ('2026-12-06', 10, 3);
		INSERT INTO jobs(job_id, kind, status) VALUES ('summary', 'summary', 'completed'), ('persona', 'persona', 'completed'), ('avatar', 'avatar', 'failed'), ('profile', 'profile', 'completed');
		INSERT INTO meta(key, value) VALUES ('chat_enabled', '1'), ('chat_summary_at', '999'), ('chat_active_rounds', '3'), ('chat_welcome_member', 'gpt');
		UPDATE meta SET value = '{"startedAt":100,"requestId":"r"}' WHERE key='extract_cursor';
	`)
	require.NoError(t, err)
}

func clearCounts(t *testing.T, store *Store) map[string]int {
	t.Helper()
	counts := make(map[string]int)
	for _, table := range tables {
		var count int
		require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM `+table.name).Scan(&count))
		counts[table.name] = count
	}
	return counts
}

func TestClear_DeletesOnlyItsOwnScopeAndPreservesBudgetAndCursor(t *testing.T) {
	for _, chat := range []bool{false, true} {
		name := "materials"
		if chat {
			name = "chat"
		}
		t.Run(name, func(t *testing.T) {
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			seedClearData(t, store)
			want := clearCounts(t, store)
			clear := func() error { return store.ClearMaterials(context.Background(), "清空素材") }
			removed := []string{"sessions", "session_models", "turns", "review_tasks", "review_reports", "profile", "summaries", "jobs"}
			if chat {
				clear = func() error { return store.ClearChat(context.Background(), "清空群聊") }
				removed = []string{"members", "chat_rounds", "chat_messages", "media"}
				want["jobs"] = 2
				want["meta"] -= 4
			}
			for _, table := range removed {
				want[table] = 0
			}
			for range 2 {
				require.NoError(t, clear(), "重复清空应安全")
				require.Equal(t, want, clearCounts(t, store))
			}
			cursor, err := store.ExtractCursor(context.Background())
			require.NoError(t, err)
			require.Equal(t, ExtractCursor{StartedAt: 100, RequestID: "r"}, cursor)
			var chatCalls, backgroundCalls int
			require.NoError(t, store.db.QueryRow(`SELECT chat_calls, background_calls FROM daily_usage`).Scan(&chatCalls, &backgroundCalls))
			require.Equal(t, 10, chatCalls)
			require.Equal(t, 3, backgroundCalls)
			if !chat {
				var summaryCount int
				require.NoError(t, store.db.QueryRow(`SELECT persona_summary_count FROM members WHERE member_key='member'`).Scan(&summaryCount))
				require.Zero(t, summaryCount)
			}
		})
	}
}

func TestClear_RejectsBothOperationsWhileAnyTaskIsRunning(t *testing.T) {
	for _, statement := range []string{
		`UPDATE review_tasks SET status='running'`,
		`UPDATE chat_rounds SET status='running'`,
		`UPDATE jobs SET status='running' WHERE kind='summary'`,
		`UPDATE jobs SET status='running' WHERE kind='persona'`,
		`UPDATE jobs SET status='running' WHERE kind='avatar'`,
		`UPDATE jobs SET status='running' WHERE kind='profile'`,
	} {
		t.Run(statement, func(t *testing.T) {
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			seedClearData(t, store)
			_, err := store.db.Exec(statement)
			require.NoError(t, err)
			before := clearCounts(t, store)
			require.ErrorIs(t, store.ClearMaterials(context.Background(), "清空素材"), ErrBusy)
			require.ErrorIs(t, store.ClearChat(context.Background(), "清空群聊"), ErrBusy)
			require.Equal(t, before, clearCounts(t, store))
		})
	}
}

func TestClear_RequiresExactConfirmation(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	seedClearData(t, store)
	before := clearCounts(t, store)
	for _, confirmation := range []string{"", "确认", "清空素材 ", "清空群聊", "清空素材\n"} {
		require.ErrorIs(t, store.ClearMaterials(context.Background(), confirmation), ErrInvalidConfirmation)
	}
	for _, confirmation := range []string{"", "确认", "清空群聊 ", "清空素材"} {
		require.ErrorIs(t, store.ClearChat(context.Background(), confirmation), ErrInvalidConfirmation)
	}
	require.Equal(t, before, clearCounts(t, store))
}

func TestClear_DeleteFailureRollsBackEveryTable(t *testing.T) {
	for _, chat := range []bool{false, true} {
		t.Run(map[bool]string{false: "materials", true: "chat"}[chat], func(t *testing.T) {
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			seedClearData(t, store)
			clear := func() error { return store.ClearMaterials(context.Background(), "清空素材") }
			table := "sessions"
			if chat {
				clear = func() error { return store.ClearChat(context.Background(), "清空群聊") }
				table = "media"
			}
			_, err := store.db.Exec(`CREATE TRIGGER prevent_clear BEFORE DELETE ON ` + table + ` BEGIN SELECT RAISE(ABORT, '清空失败测试'); END`)
			require.NoError(t, err)
			before := clearCounts(t, store)
			require.ErrorContains(t, clear(), "清空失败测试")
			require.Equal(t, before, clearCounts(t, store))
		})
	}
}
