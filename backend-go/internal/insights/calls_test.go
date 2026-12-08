package insights

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTextKind_SourcePriorityAndAmbiguity(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, explicit, source, fallback, want string
		messages, responses                    int
		wantError, local                       bool
	}{
		{name: "session-entry-before-model-history", source: "responses", messages: 9, responses: 1, want: "responses"},
		{name: "session-entry-before-fallback", source: "messages", fallback: "responses", want: "messages"},
		{name: "local-session-must-not-borrow-history", local: true, messages: 9, wantError: true},
		{name: "local-session-explicit-fallback", local: true, messages: 9, fallback: "responses", want: "responses"},
		{name: "member-majority", messages: 2, responses: 5, want: "responses"},
		{name: "member-history-before-fallback", messages: 2, responses: 5, fallback: "messages", want: "responses"},
		{name: "tied-history", messages: 3, responses: 3, wantError: true},
		{name: "tied-history-explicit-fallback", messages: 3, responses: 3, fallback: "gemini", want: "gemini"},
		{name: "no-history", wantError: true},
		{name: "no-history-explicit-fallback", fallback: "chat", want: "chat"},
		{name: "selector-preserves-kind", explicit: "responses", messages: 9, want: "responses"},
		{name: "reject-non-text-kind", explicit: "images", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			now := time.Now()
			request := TextRequest{Model: "grok-4.7", Kind: tc.explicit}
			if tc.source != "" || tc.local {
				_, err := store.db.Exec(`INSERT INTO sessions(session_key,api_type,top_model) VALUES('source',?,'grok-4.7')`, tc.source)
				require.NoError(t, err)
				request.SessionKey = "source"
			}
			for kind, count := range map[string]int{"messages": tc.messages, "responses": tc.responses} {
				if count == 0 {
					continue
				}
				_, err := store.db.Exec(`INSERT INTO sessions(session_key,last_at) VALUES(?,?)`, kind, now.UnixMilli())
				require.NoError(t, err)
				_, err = store.db.Exec(`INSERT INTO session_models(session_key,kind,channel_id,resolved_model,requested_model,success) VALUES(?,?,'history','grok-4.7','grok-alias',?)`, kind, kind, count)
				require.NoError(t, err)
			}
			got, err := store.TextKind(ctx, request, tc.fallback, now)
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			}
		})
	}
}

func TestTextKind_IgnoresOldFailedAndSubagentObservations(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	now := time.Now()
	for i, observation := range []struct {
		at                         int64
		subagent, success, failure int
	}{
		{now.AddDate(0, 0, -31).UnixMilli(), 0, 10, 0},
		{now.UnixMilli(), 1, 10, 0},
		{now.UnixMilli(), 0, 0, 10},
	} {
		key := fmt.Sprint(i)
		_, err := store.db.Exec(`INSERT INTO sessions(session_key,last_at,subagent) VALUES(?,?,?)`, key, observation.at, observation.subagent)
		require.NoError(t, err)
		_, err = store.db.Exec(`INSERT INTO session_models(session_key,kind,channel_id,resolved_model,requested_model,success,failure) VALUES(?,'messages','old','grok-4.7','grok-alias',?,?)`, key, observation.success, observation.failure)
		require.NoError(t, err)
	}
	_, err := store.TextKind(context.Background(), TextRequest{Model: "grok-4.7"}, "", now)
	require.ErrorContains(t, err, "来源入口协议")
	_, err = store.TextKind(context.Background(), TextRequest{Model: "grok-4.7", SessionKey: "missing"}, "messages", now)
	require.ErrorContains(t, err, "读取会话入口协议失败")
}
