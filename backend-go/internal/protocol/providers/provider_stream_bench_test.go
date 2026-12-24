package providers

import (
	"context"
	"io"
	"strings"
	"testing"
)

func BenchmarkClaudeProviderStream(b *testing.B) {
	const wire = "event: content_block_delta\ndata: { \"type\": \"content_block_delta\", \"index\": 0, \"delta\": { \"type\": \"text_delta\", \"text\": \" hello\" } }\n\n" +
		"event: message_stop\ndata: { \"type\": \"message_stop\" }\n\n"
	p := &ClaudeProvider{}
	ctx := context.Background()
	for b.Loop() {
		events, failure, err := p.HandleStreamResponseCtx(ctx, io.NopCloser(strings.NewReader(wire)))
		if err != nil {
			b.Fatal(err)
		}
		count := 0
		for range events {
			count++
		}
		for err := range failure {
			b.Fatal(err)
		}
		if count != 2 {
			b.Fatalf("received %d events, want 2", count)
		}
	}
}
