package session

import (
	"encoding/json"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/protocol/types"
)

var benchmarkHistoryText string
var benchmarkHistoryItems []types.ResponsesItem

func BenchmarkCloneResponsesHistory(b *testing.B) {
	items := make([]types.ResponsesItem, 256)
	for i := range items {
		items[i] = types.ResponsesItem{Type: "message", Role: "user", Content: []any{map[string]any{"type": "input_text", "text": strings.Repeat("上下文 example ", 128)}}}
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := cloneResponsesItems(items); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionHistoryJSON(b *testing.B) {
	for _, test := range []struct {
		name  string
		count int
	}{
		{name: "短历史", count: 8},
		{name: "长历史", count: 1024},
	} {
		b.Run(test.name, func(b *testing.B) {
			items := make([]types.ResponsesItem, test.count)
			for i := range items {
				items[i] = types.ResponsesItem{Type: "message", Role: "user", Content: []any{map[string]any{"type": "input_text", "text": strings.Repeat("上下文 example ", 512)}}}
			}
			text, err := encodeSessionHistory(items)
			if err != nil {
				b.Fatal(err)
			}
			b.Run("整数组编码", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(text)))
				for b.Loop() {
					data, err := json.Marshal(items)
					if err != nil {
						b.Fatal(err)
					}
					benchmarkHistoryText = string(data)
				}
			})
			b.Run("逐条编码", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(text)))
				for b.Loop() {
					benchmarkHistoryText, err = encodeSessionHistory(items)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("整数组解码", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(text)))
				for b.Loop() {
					var decoded []types.ResponsesItem
					if err := json.Unmarshal([]byte(text), &decoded); err != nil {
						b.Fatal(err)
					}
					benchmarkHistoryItems = decoded
				}
			})
			b.Run("逐条解码", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(text)))
				for b.Loop() {
					benchmarkHistoryItems, err = decodeSessionHistory(text)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
