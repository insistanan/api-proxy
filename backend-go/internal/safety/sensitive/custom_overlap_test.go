package sensitive

import (
	"slices"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func custom(rule string, start, end int, text string) CustomMatch {
	return CustomMatch{Rule: rule, Type: "T", Original: text[start:end], Start: start, End: end}
}

func TestResolveCustomOverlaps(t *testing.T) {
	const text = "0123456789abcdefghij"
	type span struct {
		rule       string
		start, end int
	}
	cases := []struct {
		name  string
		input []CustomMatch
		want  []span
	}{
		{"有间隔的命中原样保留", []CustomMatch{custom("a", 0, 3, text), custom("b", 5, 8, text)}, []span{{"a", 0, 3}, {"b", 5, 8}}},
		{"首尾相接合并，避免占位符背靠背", []CustomMatch{custom("a", 0, 3, text), custom("b", 3, 6, text)}, []span{{"a", 0, 6}}},
		{"同一规则的连续命中也合并", []CustomMatch{custom("a", 0, 1, text), custom("a", 1, 2, text), custom("a", 2, 3, text)}, []span{{"a", 0, 3}}},
		{"同区间取配置靠前的规则", []CustomMatch{custom("a", 2, 8, text), custom("b", 2, 8, text)}, []span{{"a", 2, 8}}},
		{"同起点取更长者的规则", []CustomMatch{custom("short", 2, 5, text), custom("long", 2, 9, text)}, []span{{"long", 2, 9}}},
		{"被完全包含的命中并入外层", []CustomMatch{custom("outer", 0, 10, text), custom("inner", 3, 6, text)}, []span{{"outer", 0, 10}}},
		{"部分重叠合并为并集，规则取先开始者", []CustomMatch{custom("a", 0, 6, text), custom("b", 4, 12, text)}, []span{{"a", 0, 12}}},
		{"链式重叠合并", []CustomMatch{custom("a", 0, 5, text), custom("b", 3, 8, text), custom("c", 6, 11, text), custom("d", 14, 16, text)}, []span{{"a", 0, 11}, {"d", 14, 16}}},
		{"输入乱序也可处理", []CustomMatch{custom("b", 4, 12, text), custom("a", 0, 6, text)}, []span{{"a", 0, 12}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved := ResolveCustomOverlaps(tc.input)
			var got []span
			last := -1
			for _, match := range resolved {
				got = append(got, span{match.Rule, match.Start, match.End})
				require.False(t, match.Start <= last, "结果仍有重叠或相接: %+v", resolved)
				last = match.End
				require.Falsef(t, text[match.Start:match.End] != match.Original, "合并后原文 %q 与区间 [%d,%d) 不一致", match.Original, match.Start, match.End)
			}
			require.Falsef(t, !slices.Equal(got, tc.want), "得到 %v，期望 %v", got, tc.want)
		})
	}
}
func TestResolveCustomOverlapsCoversEveryMatchedByte(t *testing.T) {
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
	resolved := ResolveCustomOverlaps(raw)
	after := make([]bool, len(text))
	for _, match := range resolved {
		for index := match.Start; index < match.End; index++ {
			require.False(t, after[index], "字节 %d 被重复覆盖: %+v", index, resolved)
			after[index] = true
		}
	}
	require.True(t, slices.Equal(covered, after), "重叠整理改变了被掩码的字节范围:\n整理前 %v\n整理后 %v", covered, after)
}
