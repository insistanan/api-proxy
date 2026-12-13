package sensitive

import (
	"slices"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func redaction(rule string, start, end int, text string) RedactionMatch {
	return RedactionMatch{Rule: rule, Type: "T", Original: text[start:end], Start: start, End: end}
}

func TestMaskBatchAdd_OverlapMerge(t *testing.T) {
	// 使用非标识符 ASCII 字符避免触发嵌入标识符边界扩展，专注验证区间合并与规则优先级。
	const text = "!@#$%^&*()-+=:;,.?/|"
	type span struct {
		rule       string
		start, end int
	}
	cases := []struct {
		name  string
		input []RedactionMatch
		want  []span
	}{
		{"有间隔的命中原样保留", []RedactionMatch{redaction("a", 0, 3, text), redaction("b", 5, 8, text)}, []span{{"a", 0, 3}, {"b", 5, 8}}},
		{"首尾相接合并，避免占位符背靠背", []RedactionMatch{redaction("a", 0, 3, text), redaction("b", 3, 6, text)}, []span{{"a", 0, 6}}},
		{"同一规则的连续命中也合并", []RedactionMatch{redaction("a", 0, 1, text), redaction("a", 1, 2, text), redaction("a", 2, 3, text)}, []span{{"a", 0, 3}}},
		{"同区间取配置靠前的规则", []RedactionMatch{redaction("a", 2, 8, text), redaction("b", 2, 8, text)}, []span{{"a", 2, 8}}},
		{"同起点取更长者的规则", []RedactionMatch{redaction("short", 2, 5, text), redaction("long", 2, 9, text)}, []span{{"long", 2, 9}}},
		{"被完全包含的命中并入外层", []RedactionMatch{redaction("outer", 0, 10, text), redaction("inner", 3, 6, text)}, []span{{"outer", 0, 10}}},
		{"部分重叠合并为并集，规则取先开始者", []RedactionMatch{redaction("a", 0, 6, text), redaction("b", 4, 12, text)}, []span{{"a", 0, 12}}},
		{"链式重叠合并", []RedactionMatch{redaction("a", 0, 5, text), redaction("b", 3, 8, text), redaction("c", 6, 11, text), redaction("d", 14, 16, text)}, []span{{"a", 0, 11}, {"d", 14, 16}}},
		{"输入乱序也可处理", []RedactionMatch{redaction("b", 4, 12, text), redaction("a", 0, 6, text)}, []span{{"a", 0, 12}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vault := NewVault()
			var batch MaskBatch
			require.NoError(t, batch.Add(vault, text, tc.input))
			var got []span
			last := -1
			for _, match := range batch.resolved {
				got = append(got, span{match.Rule, match.Start, match.End})
				require.False(t, match.Start <= last, "结果仍有重叠或相接: %+v", batch.resolved)
				last = match.End
				require.Equal(t, text[match.Start:match.End], match.Original, "合并后原文与区间不一致")
			}
			require.True(t, slices.Equal(got, tc.want), "得到 %v，期望 %v", got, tc.want)

			masked, err := vault.MaskOverlapping(text, tc.input)
			require.NoError(t, err)
			require.Equal(t, text, vault.Restore(masked))
		})
	}
}

func TestMaskBatchAdd_CoversEveryMatchedByte(t *testing.T) {
	const text = "ALPHA-BRAVO-7 与 代号-零号-九"
	detector, err := NewCustomDetector(config.CustomRulesConfig{Enabled: true, Rules: []config.CustomRuleItem{
		{Name: "proj", Type: "PROJ", Pattern: `ALPHA-BRAVO`},
		{Name: "code", Type: "CODE", Pattern: `BRAVO-\d`},
		{Name: "cn", Type: "CN", Pattern: `代号-零号`},
		{Name: "cn2", Type: "CN2", Pattern: `零号-九`},
	}})
	require.NoError(t, err, "创建检测器失败: %v", err)
	raw := detector.FindAll(text)
	covered := make([]bool, len(text))
	for _, match := range raw {
		for index := match.Start; index < match.End; index++ {
			covered[index] = true
		}
	}
	vault := NewVault()
	var batch MaskBatch
	require.NoError(t, batch.Add(vault, text, raw))
	after := make([]bool, len(text))
	for _, match := range batch.resolved {
		for index := match.Start; index < match.End; index++ {
			require.False(t, after[index], "字节 %d 被重复覆盖: %+v", index, batch.resolved)
			after[index] = true
		}
	}
	require.True(t, slices.Equal(covered, after), "重叠整理改变了被掩码的字节范围:\n整理前 %v\n整理后 %v", covered, after)
}
