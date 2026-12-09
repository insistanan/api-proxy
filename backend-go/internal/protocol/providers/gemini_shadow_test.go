package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func shadowTurn(text string) GeminiShadowTurn {
	return GeminiShadowTurn{AssistantContent: map[string]interface{}{"parts": []interface{}{map[string]interface{}{"text": text, "thoughtSignature": "signed"}}}}
}

func shadowPersistence(t *testing.T) (*session.SessionManager, *conversation.Registry, string) {
	t.Helper()
	db, err := sqlitedb.Open(filepath.Join(t.TempDir(), "conversation.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	registry, err := conversation.NewPersistentRegistryWithDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Stop()) })
	manager, err := session.NewPersistentSessionManagerWithDB(db, time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(manager.Stop)
	require.NoError(t, manager.BindRegistry(registry))
	record, err := registry.ObserveRequestWithError(t.Context(), conversation.Observation{APIKind: "messages", Model: "m"})
	require.NoError(t, err)
	return manager, registry, record.ID
}

func TestGeminiShadowStore_InstancesAreIsolated(t *testing.T) {
	first, second := NewGeminiShadowStore(nil), NewGeminiShadowStore(nil)
	t.Cleanup(func() { require.NoError(t, first.Close()); require.NoError(t, second.Close()) })
	require.NoError(t, first.Record(t.Context(), "p", "c", shadowTurn("answer")))
	snapshot, err := second.Get(t.Context(), "p", "c")
	require.NoError(t, err)
	require.Empty(t, snapshot.Turns)
	require.NoError(t, second.Close())
	snapshot, err = first.Get(t.Context(), "p", "c")
	require.NoError(t, err)
	require.Len(t, snapshot.Turns, 1)
	_, err = second.Get(t.Context(), "p", "c")
	require.ErrorContains(t, err, "已关闭")
	require.ErrorContains(t, second.Record(t.Context(), "p", "c", shadowTurn("late")), "已关闭")
}

func TestGeminiShadowStore_ConcurrentAppendRestoresCompleteHistory(t *testing.T) {
	persistence, _, id := shadowPersistence(t)
	store := NewGeminiShadowStore(persistence)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	require.NoError(t, store.Record(t.Context(), "p", id, shadowTurn("first")))
	_, err := store.Get(t.Context(), "p", id)
	require.NoError(t, err)
	var workers sync.WaitGroup
	errors := make(chan error, 24)
	for i := range 24 {
		workers.Go(func() {
			if err := store.Record(t.Context(), "p", id, shadowTurn(fmt.Sprint(i))); err != nil {
				errors <- err
				return
			}
			_, err := store.Get(t.Context(), "p", id)
			errors <- err
		})
	}
	workers.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	snapshot, err := store.Get(t.Context(), "p", id)
	require.NoError(t, err)
	require.Len(t, snapshot.Turns, 25)
	store.ClearConversation(id)
	restored, err := store.Get(t.Context(), "p", id)
	require.NoError(t, err)
	require.Equal(t, snapshot, restored)
}

// 包装真实持久层，固定加载已读出数据、尚未交回缓存的交错位置。
type blockedShadowLoad struct {
	GeminiShadowPersistence
	loaded chan struct{}
	resume chan struct{}
	once   sync.Once
}

func (p *blockedShadowLoad) LoadGeminiShadows(ctx context.Context, provider, id string) ([]json.RawMessage, error) {
	data, err := p.GeminiShadowPersistence.LoadGeminiShadows(ctx, provider, id)
	if provider == "blocked" {
		p.once.Do(func() { close(p.loaded); <-p.resume })
	}
	return data, err
}

func TestGeminiShadowStore_LoadDoesNotBlockOtherSessionsOrReviveDeletedCache(t *testing.T) {
	persistence, registry, id := shadowPersistence(t)
	require.NoError(t, persistence.AppendGeminiShadow(t.Context(), "blocked", id, json.RawMessage(`{"AssistantContent":{"parts":[{"text":"old"}]}}`)))
	blocked := &blockedShadowLoad{GeminiShadowPersistence: persistence, loaded: make(chan struct{}), resume: make(chan struct{})}
	store := NewGeminiShadowStore(blocked)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	registry.RegisterCacheInvalidator("gemini", store.ClearConversation)
	done := make(chan error, 1)
	go func() { _, err := store.Get(t.Context(), "blocked", id); done <- err }()
	<-blocked.loaded
	// 不同分片才是承诺的独立并发边界，固定容量允许少量散列碰撞。
	other := "other"
	for store.shard(geminiShadowKey{"blocked", id}) == store.shard(geminiShadowKey{other, id}) {
		other += "x"
	}
	progress := make(chan error, 1)
	go func() { progress <- store.Record(t.Context(), other, id, shadowTurn("other")) }()
	select {
	case err := <-progress:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		close(blocked.resume)
		t.Fatal("加载阻塞了其他会话")
	}
	require.NoError(t, registry.DeleteWithHistory(t.Context(), id, persistence))
	close(blocked.resume)
	require.NoError(t, <-done)
	snapshot, err := store.Get(t.Context(), "blocked", id)
	require.NoError(t, err)
	require.Empty(t, snapshot.Turns, "删除过程中读出的历史不能重新缓存")
}

func TestGeminiShadowStore_CloseWaitsForIO(t *testing.T) {
	persistence, _, id := shadowPersistence(t)
	blocked := &blockedShadowLoad{GeminiShadowPersistence: persistence, loaded: make(chan struct{}), resume: make(chan struct{})}
	store := NewGeminiShadowStore(blocked)
	done := make(chan error, 1)
	go func() { _, err := store.Get(t.Context(), "blocked", id); done <- err }()
	<-blocked.loaded
	closed := make(chan error, 1)
	go func() { closed <- store.Close() }()
	close(blocked.resume)
	require.NoError(t, <-done)
	require.NoError(t, <-closed)
	_, err := store.Get(t.Context(), "p", id)
	require.ErrorContains(t, err, "已关闭")
	store.mu.Lock()
	require.Nil(t, store.idleTimer)
	require.Empty(t, store.sessions)
	store.mu.Unlock()
}

func TestGeminiShadowStore_DeletedLeaseRejectsLateProviderResult(t *testing.T) {
	persistence, registry, id := shadowPersistence(t)
	store := NewGeminiShadowStore(persistence)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	registry.RegisterCacheInvalidator("gemini", store.ClearConversation)
	ctx := registry.WithRequestLease(t.Context(), id)
	input := RequestInput{Ctx: WithCacheLease(ctx, conversation.RequestLeaseFrom(ctx).Store), GeminiShadows: store, ConversationID: id, Body: []byte(sampleClaudeBody)}
	provider := &GeminiProvider{}
	outcome, err := provider.BuildRequest(input, &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://example.test", ServiceType: "gemini"}}, "key")
	require.NoError(t, err)
	require.NoError(t, outcome.Request.Body.Close())
	require.NoError(t, registry.DeleteWithHistory(t.Context(), id, persistence))
	_, err = provider.ConvertToClaudeResponse(&types.ProviderResponse{Body: []byte(`{"candidates":[{"content":{"parts":[{"text":"late","thoughtSignature":"signed"}]},"finishReason":"STOP"}]}`)})
	require.NoError(t, err)
	snapshot, err := store.Get(t.Context(), provider.shadowProviderID, id)
	require.NoError(t, err)
	require.Empty(t, snapshot.Turns)
}

// 固定持久化已追加、热缓存尚未更新的交错位置。
type blockedShadowAppend struct {
	GeminiShadowPersistence
	appended chan struct{}
	resume   chan struct{}
}

func (p *blockedShadowAppend) AppendGeminiShadow(ctx context.Context, provider, id string, turn json.RawMessage) error {
	if err := p.GeminiShadowPersistence.AppendGeminiShadow(ctx, provider, id, turn); err != nil {
		return err
	}
	close(p.appended)
	<-p.resume
	return nil
}

func TestGeminiShadowStore_DeletionOnlyInvalidatesMatchingAppend(t *testing.T) {
	for _, target := range []string{"unrelated", "self", "all"} {
		t.Run(target, func(t *testing.T) {
			persistence, registry, id := shadowPersistence(t)
			first, err := json.Marshal(shadowTurn("first"))
			require.NoError(t, err)
			require.NoError(t, persistence.AppendGeminiShadow(t.Context(), "p", id, first))
			blocked := &blockedShadowAppend{GeminiShadowPersistence: persistence, appended: make(chan struct{}), resume: make(chan struct{})}
			store := NewGeminiShadowStore(blocked)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			registry.RegisterCacheInvalidator("gemini", store.ClearConversation)
			snapshot, err := store.Get(t.Context(), "p", id)
			require.NoError(t, err)
			require.Len(t, snapshot.Turns, 1)
			done := make(chan error, 1)
			go func() { done <- store.Record(t.Context(), "p", id, shadowTurn("second")) }()
			<-blocked.appended
			var deleteErr error
			switch target {
			case "unrelated":
				store.ClearConversation("another-conversation")
			case "self":
				deleteErr = registry.DeleteWithHistory(t.Context(), id, persistence)
			case "all":
				deleteErr = registry.DeleteWithHistory(t.Context(), "", persistence)
			}
			close(blocked.resume)
			require.NoError(t, <-done)
			require.NoError(t, deleteErr)
			snapshot, err = store.Get(t.Context(), "p", id)
			require.NoError(t, err)
			if target == "unrelated" {
				require.Len(t, snapshot.Turns, 2, "删除其他会话不能丢弃当前会话的热缓存更新")
			} else {
				require.Empty(t, snapshot.Turns, "删除后不能由在途追加重新缓存历史")
			}
		})
	}
}
