package contract

import (
	"github.com/stretchr/testify/require"
)

import "testing"

func TestDetectCompactionResponsesInputShapes(t *testing.T) {
	for _, tc := range []struct {
		name, body, kind, evidence string
	}{
		{"字符串输入", `{"model":"m","input":"保留原始上下文"}`, "", ""},
		{"压缩触发项", `{"input":[{"type":"compaction_trigger"}]}`, "native", "compaction_trigger"},
		{"历史压缩项", `{"input":[{"type":"compaction"}]}`, "history", "compaction"},
		{"缺少输入", `{"model":"m"}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := DetectCompaction("responses", "/v1/responses", []byte(tc.body))
			require.False(t, err != nil, "合法输入不能报错: %v", err)
			require.Falsef(t, r.Kind != tc.kind || r.Evidence != tc.evidence, "识别结果 = %q/%q, 期望 %q/%q", r.Kind, r.Evidence, tc.kind, tc.evidence)
		})
	}
}

func TestDetectCompactionRejectsInvalidInput(t *testing.T) {
	for _, body := range []string{
		`{"input":123}`,
		`{"input":{"type":"compaction"}}`,
		`{"input":[{"type":1}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			if _, err := DetectCompaction("responses", "/v1/responses", []byte(body)); err == nil {
				t.Fatal("非法 input 结构必须返回错误")
			}
		})
	}
}
