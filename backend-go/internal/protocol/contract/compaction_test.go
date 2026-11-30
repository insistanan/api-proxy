package contract

import (
	"bytes"
	"strings"
	"testing"
)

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
		{"工具内同名字段", "responses", "/v1/responses", `{"input":[{"type":"function_call","arguments":{"type":"compaction_trigger"}}]}`, ""},
		{"字段名大小写保持区分", "responses", "/v1/responses", `{"input":[{"Type":"compaction_trigger"}]}`, ""},
		{"重复字段取最终值", "responses", "/v1/responses", `{"input":[{"type":"compaction_trigger","type":"message"}]}`, ""},
		{"重复输入取最终值", "responses", "/v1/responses", `{"input":[{"type":"compaction_trigger"}],"input":[]}`, ""},
		{"触发覆盖自动策略", "responses", "/v1/responses", `{"context_management":[{"type":"compaction"}],"input":[{"type":"compaction_trigger"}]}`, "native"},
		{"Messages历史块", "messages", "/v1/messages", `{"messages":[{"content":[{"type":"compaction","content":"摘要"}]}]}`, "history"},
		{"空对象条目", "responses", "/v1/responses", `{"input":[null,{"type":"compaction_summary"}]}`, "history"},
		{"非字符串类型不触发", "responses", "/v1/responses", `{"input":[{"type":123}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectCompaction(tc.protocol, tc.path, []byte(tc.body))
			if err != nil || got.Kind != tc.kind {
				t.Fatalf("got=%+v err=%v", got, err)
			}
		})
	}
}

func TestDetectCompaction_LongPayloadPreservesInput(t *testing.T) {
	body := []byte(`{"input":[{"type":"function_call_output","output":"` + strings.Repeat("长上下文", 8192) + `"},{"type":"compaction_trigger"}]}`)
	before := bytes.Clone(body)
	got, err := DetectCompaction("responses", "/v1/responses", body)
	if err != nil || got.Kind != "native" || got.Evidence != "compaction_trigger" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if !bytes.Equal(body, before) {
		t.Fatal("压缩识别不得修改调用方正文")
	}
}

func TestDetectCompaction_RejectsInvalidJSON(t *testing.T) {
	for _, body := range []string{`{"input":[}`, `{"input":[]} {}`, `[]`, `"text"`} {
		if _, err := DetectCompaction("responses", "/v1/responses/compact", []byte(body)); err == nil {
			t.Fatalf("无效请求仍须报告错误: %s", body)
		}
	}
}
