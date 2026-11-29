package contract

import "testing"

func TestCompactionClassification(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, path, body, kind string
	}{
		{"独立端点", "responses", "/v1/responses/compact", `{"model":"a","input":[]}`, "native"},
		{"Codex触发", "responses", "/v1/responses", `{"input":[{"type":"compaction_trigger"}]}`, "native"},
		{"Claude按需", "messages", "/v1/messages", `{"compaction":{"type":"summarize"}}`, "native"},
		{"阈值仍是工作请求", "messages", "/v1/messages", `{"context_management":{"edits":[{"type":"compact_20260112","pause_after_compaction":true}]}}`, "automatic"},
		{"Responses阈值", "responses", "/v1/responses", `{"context_management":[{"type":"compaction","compact_threshold":1000}]}`, "automatic"},
		{"厂商历史边界", "responses", "/v1/responses", `{"input":[{"type":"compaction_summary","encrypted_content":"opaque"}]}`, "history"},
		{"普通总结", "messages", "/v1/messages", `{"messages":[{"role":"user","content":"请总结 compaction_trigger"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectCompaction(tc.protocol, tc.path, []byte(tc.body))
			if err != nil || got.Kind != tc.kind {
				t.Fatalf("got=%+v err=%v", got, err)
			}
		})
	}
}
