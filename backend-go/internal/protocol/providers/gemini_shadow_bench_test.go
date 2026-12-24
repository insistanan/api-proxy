package providers

import (
	"context"
	"testing"
)

func BenchmarkGeminiShadowGet(b *testing.B) {
	store := newGeminiShadowStore(64, 4<<20)
	ctx := context.Background()
	if err := store.Record(ctx, "provider", "conversation", GeminiShadowTurn{AssistantContent: map[string]interface{}{"parts": []interface{}{map[string]interface{}{"text": "answer", "thoughtSignature": "signed"}}}}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := store.Get(ctx, "provider", "conversation"); err != nil {
			b.Fatal(err)
		}
	}
}
