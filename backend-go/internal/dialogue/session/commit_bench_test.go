package session

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/types"
)

// 普通续轮的提交耗时：每轮追加 1 条，不应随已有历史长度增长。
func BenchmarkCommitWithHistoryLength(b *testing.B) {
	content := strings.Repeat("x", 1024)
	for _, length := range []int{10, 100, 1000} {
		b.Run(fmt.Sprint(length), func(b *testing.B) {
			store, err := newSQLiteStore(filepath.Join(b.TempDir(), "bench.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = store.close() })
			ctx := context.Background()
			now := time.Now()
			session := &Session{ID: "bench", CreatedAt: now, LastAccessAt: now}
			if _, err := store.create(ctx, session, 0, nil); err != nil {
				b.Fatal(err)
			}
			session.Messages = make([]types.ResponsesItem, length)
			for i := range session.Messages {
				session.Messages[i] = types.ResponsesItem{Type: "message", Content: content}
			}
			full, err := encodeHistoryItems(session.Messages, 0)
			if err != nil {
				b.Fatal(err)
			}
			session.Version = 1
			if err := store.commit(ctx, session, historyWrite{items: full}, 0, false, "", "", ""); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				base := len(session.Messages)
				session.Messages = append(session.Messages, types.ResponsesItem{Type: "message", Content: content})
				items, err := encodeHistoryItems(session.Messages[base:], base)
				if err != nil {
					b.Fatal(err)
				}
				expected := session.Version
				session.Version++
				if err := store.commit(ctx, session, historyWrite{base: base, items: items}, expected, false, "", "", ""); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
