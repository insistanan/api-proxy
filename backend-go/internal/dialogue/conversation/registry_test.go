package conversation

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeliveryTarget_LateFinalizerKeepsLatestDelivery(t *testing.T) {
	registry := NewRegistry()
	t.Cleanup(func() { require.NoError(t, registry.Stop()) })
	rec := mustObserve(t, registry, Observation{APIKind: "messages"})
	early := DeliveryTarget{Kind: "messages", ChannelID: "first", Model: "A", DeliveredAt: time.Unix(1, 0)}
	late := DeliveryTarget{Kind: "messages", ChannelID: "second", Model: "B", DeliveredAt: time.Unix(2, 0)}
	registry.MarkSuccess(rec.ID, late)
	registry.MarkSuccess(rec.ID, early)
	got, err := registry.Lookup(context.Background(), rec.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, late, got.LastDelivered)
}

func TestDeliveryTarget_ReadsLegacyObservation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		failed bool
	}{
		{name: "旧收尾时间不能证明交付来源"},
		{name: "失败尝试不能作为来源", failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "conversations.db")
			registry, err := NewPersistentRegistry(path)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, registry.Stop()) })
			rec := mustObserve(t, registry, Observation{APIKind: "messages", Model: "entry"})
			registry.MarkSuccess(rec.ID, DeliveryTarget{Kind: "messages", ChannelName: "main", Model: "B"})
			if tc.failed {
				registry.MarkAttempt(rec.ID, "messages", 0, "main", "entry", "A", false)
				registry.MarkFailure(rec.ID, "messages", "上游不可用")
			}
			registry.MarkComplete(rec.ID, "messages")
			_, err = registry.store.db.Exec("UPDATE conversations SET last_resolved_json = json_remove(last_resolved_json, '$.delivered') WHERE id = ?", rec.ID)
			require.NoError(t, err)
			require.NoError(t, registry.Stop())

			restored, err := NewPersistentRegistry(path)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, restored.Stop()) })
			got, err := restored.Lookup(context.Background(), rec.ID)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.Empty(t, got.LastDelivered)
			require.NotNil(t, got.LastResolved)
		})
	}
}

func TestResolveExistingRecordIDDoesNotCreateRecord(t *testing.T) {
	registry := NewRegistry()
	defer registry.Stop()

	identity := Identity{ExplicitID: "response-thread-1", Source: "previous_response"}
	if got := mustResolve(t, registry, "responses", identity); got != "" {
		t.Fatalf("missing identity resolved to %q", got)
	}
	if got := len(mustList(t, registry)); got != 0 {
		t.Fatalf("lookup created %d records", got)
	}

	record := mustObserve(t, registry, Observation{
		APIKind:  "responses",
		Identity: identity,
	})
	registry.MarkComplete(record.ID, "responses")
	if got := mustResolve(t, registry, "responses", identity); got != record.ID {
		t.Fatalf("resolved record ID = %q, want %q", got, record.ID)
	}
}

func TestRegistryContinuesUniqueCursorHistory(t *testing.T) {
	registry := NewRegistry()
	defer registry.Stop()

	first := mustObserve(t, registry, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", ScopeID: "workspace-a", LaneHash: "lane-main"},
		Transcript: Transcript{PrefixHashes: []string{"h1"}},
		Prompts:    []string{"第一轮"},
	})
	registry.MarkComplete(first.ID, "messages")

	continued := mustObserve(t, registry, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", ScopeID: "workspace-a", LaneHash: "lane-main"},
		Transcript: Transcript{PrefixHashes: []string{"h1", "h2", "h3"}},
		Prompts:    []string{"第二轮"},
	})
	require.False(t, continued.ID != first.ID, "strict history extension created a new conversation: got %s want %s", continued.ID, first.ID)
	require.False(t, continued.IdentitySource != "unique_history_extension", "identity source = %q", continued.IdentitySource)
}

func TestRegistryDoesNotMergeIdenticalRequestsOrAmbiguousHistory(t *testing.T) {
	registry := NewRegistry()
	defer registry.Stop()
	identity := Identity{ClientFamily: "cursor", LaneHash: "lane-main"}

	first := mustObserve(t, registry, Observation{APIKind: "messages", Identity: identity, Transcript: Transcript{PrefixHashes: []string{"h1"}}})
	registry.MarkComplete(first.ID, "messages")
	duplicate := mustObserve(t, registry, Observation{APIKind: "messages", Identity: identity, Transcript: Transcript{PrefixHashes: []string{"h1"}}})
	registry.MarkComplete(duplicate.ID, "messages")
	require.False(t, duplicate.ID == first.ID, "identical requests without an explicit ID were merged")

	ambiguous := mustObserve(t, registry, Observation{APIKind: "messages", Identity: identity, Transcript: Transcript{PrefixHashes: []string{"h1", "h2"}}})
	require.False(t, ambiguous.ID == first.ID || ambiguous.ID == duplicate.ID, "ambiguous history was merged into an existing conversation")
	require.False(t, ambiguous.IdentitySource != "ambiguous_history", "identity source = %q", ambiguous.IdentitySource)
}

func TestRegistrySeparatesCursorAgentLanesWithSameRootID(t *testing.T) {
	registry := NewRegistry()
	defer registry.Stop()

	mainConversation := mustObserve(t, registry, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", ExplicitID: "composer-1", LaneHash: "lane-main", Source: "request_conversation"},
		Transcript: Transcript{PrefixHashes: []string{"main-h1"}},
	})
	registry.MarkComplete(mainConversation.ID, "messages")

	subagent := mustObserve(t, registry, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", ExplicitID: "composer-1", LaneHash: "lane-sub", Source: "request_conversation"},
		Transcript: Transcript{PrefixHashes: []string{"sub-h1"}},
	})
	registry.MarkComplete(subagent.ID, "messages")
	require.False(t, subagent.ID == mainConversation.ID, "different Cursor agent lanes were merged")
	require.False(t, subagent.ParentConversationID != mainConversation.ID, "parent conversation = %q, want %q", subagent.ParentConversationID, mainConversation.ID)

	continuedSubagent := mustObserve(t, registry, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", ExplicitID: "composer-1", LaneHash: "lane-sub", Source: "request_conversation"},
		Transcript: Transcript{PrefixHashes: []string{"sub-h1", "sub-h2"}},
	})
	require.False(t, continuedSubagent.ID != subagent.ID, "subagent lane did not remain stable: got %s want %s", continuedSubagent.ID, subagent.ID)
}

func TestPersistentRegistryRestoresCursorHistoryFrontier(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "conversations.db")
	registry, err := NewPersistentRegistry(dbPath)
	require.NoError(t, err, "NewPersistentRegistry() error = %v", err)
	first := mustObserve(t, registry, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", LaneHash: "lane-main"},
		Transcript: Transcript{PrefixHashes: []string{"h1"}},
	})
	registry.MarkComplete(first.ID, "messages")
	registry.Stop()

	restored, err := NewPersistentRegistry(dbPath)
	require.NoError(t, err, "restore registry error = %v", err)
	defer restored.Stop()
	continued := mustObserve(t, restored, Observation{
		APIKind:    "messages",
		Identity:   Identity{ClientFamily: "cursor", LaneHash: "lane-main"},
		Transcript: Transcript{PrefixHashes: []string{"h1", "h2"}},
	})
	require.False(t, continued.ID != first.ID, "persisted frontier did not continue: got %s want %s", continued.ID, first.ID)
}

func TestPersistentRegistryRestoresNameImageFingerprintsAndResponseAlias(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "conversations.db")
	registry, err := NewPersistentRegistry(dbPath)
	require.NoError(t, err, "NewPersistentRegistry() error = %v", err)

	created := mustObserve(t, registry, Observation{
		APIKind:           "responses",
		ConversationID:    "thread_123",
		Model:             "gpt-5",
		Prompts:           []string{"请分析这张图片"},
		ImageFingerprints: []string{"sha256:image-a"},
	})
	require.False(t, created == nil, "ObserveRequest() returned nil")
	if _, err := registry.SetName(context.Background(), created.ID, "图片分析"); err != nil {
		t.Fatalf("SetName() error = %v", err)
	}
	require.NoError(t, registry.AssociateExternalID(created.ID, "responses", "resp_123"), "AssociateExternalID() error =")
	require.NoError(t, registry.SaveConversationImageUnderstanding(context.Background(), created.ID, "image-cache-key", "第一张图片的描述"), "SaveConversationImageUnderstanding() error =")
	registry.Stop()
	legacyStore, err := NewSQLiteStore(dbPath)
	require.NoError(t, err, "open legacy store error = %v", err)
	if _, err := legacyStore.db.Exec(`UPDATE conversations
		SET route_override_json = '{"kind":"","channelIndex":0}', last_resolved_json = 'null'
		WHERE id = ?`, created.ID); err != nil {
		t.Fatalf("prepare legacy optional JSON error = %v", err)
	}
	require.NoError(t, legacyStore.Close(), "close legacy store error =")

	restored, err := NewPersistentRegistry(dbPath)
	require.NoError(t, err, "restore NewPersistentRegistry() error = %v", err)
	defer restored.Stop()

	continued := mustObserve(t, restored, Observation{
		APIKind:        "responses",
		ConversationID: "resp_123",
		Prompts:        []string{"继续"},
	})
	require.False(t, continued.ID != created.ID, "response alias should keep the same conversation: got %s want %s", continued.ID, created.ID)
	require.False(t, continued.Name != "图片分析", "name = %q, want %q", continued.Name, "图片分析")
	require.False(t, continued.RouteOverride != nil, "RouteOverride = %#v, want nil", continued.RouteOverride)
	require.False(t, continued.LastResolved != nil, "LastResolved = %#v, want nil", continued.LastResolved)
	require.Falsef(t, len(continued.ImageFingerprints) != 1 || continued.ImageFingerprints[0] != "sha256:image-a", "image fingerprints = %#v", continued.ImageFingerprints)
	if result, ok, err := restored.LoadConversationImageUnderstanding(context.Background(), created.ID, "image-cache-key"); err != nil || !ok || result != "第一张图片的描述" {
		t.Fatalf("LoadConversationImageUnderstanding() = (%q, %v, %v)", result, ok, err)
	}
	require.NoError(t, restored.DeleteWithHistory(context.Background(), created.ID, recordOnlyHistory{}), "Delete() error =")
	if _, ok := restored.Get(created.ID); ok {
		t.Fatal("deleted conversation is still available")
	}
	require.Error(t, restored.SaveConversationImageUnderstanding(context.Background(), created.ID, "image-cache-key", "不应写回"), "saving image result after delete should fail")
	var imageRows int
	require.NoError(t, restored.store.db.QueryRow("SELECT COUNT(*) FROM conversation_image_understandings WHERE conversation_id = ?", created.ID).Scan(&imageRows), "count image rows error =")
	require.False(t, imageRows != 0, "image rows after delete = %d", imageRows)
}

func TestPersistentRegistryDeleteAllClearsRecordsAliasesAndImageResults(t *testing.T) {
	registry, err := NewPersistentRegistry(filepath.Join(t.TempDir(), "conversations.db"))
	require.NoError(t, err, "NewPersistentRegistry() error = %v", err)
	defer registry.Stop()

	for index, externalID := range []string{"resp_a", "resp_b"} {
		record := mustObserve(t, registry, Observation{APIKind: "responses", ConversationID: externalID, FirstPrompt: externalID})
		require.False(t, record == nil, "record %d is nil", index)
		require.NoError(t, registry.AssociateExternalID(record.ID, "responses", externalID+"_alias"), "AssociateExternalID() error =")
		require.NoError(t, registry.SaveConversationImageUnderstanding(context.Background(), record.ID, "cache", "result"), "SaveConversationImageUnderstanding() error =")
	}

	require.NoError(t, registry.DeleteWithHistory(context.Background(), "", recordOnlyHistory{}), "DeleteAll() error =")
	if got := len(mustList(t, registry)); got != 0 {
		t.Fatalf("records after DeleteAll() = %d", got)
	}
	for _, table := range []string{"conversations", "conversation_aliases", "conversation_lineages", "conversation_image_understandings"} {
		var count int
		if err := registry.store.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
			t.Fatalf("count %s error = %v", table, err)
		}
		require.False(t, count != 0, "%s rows after DeleteAll() = %d", table, count)
	}
}
