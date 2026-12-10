package sensitive

import (
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

const (
	testCardA = "4111111111111111" // Luhn 有效
	testCardB = "5500005555555559" // Luhn 有效
	testBad   = "4111111111111112" // Luhn 无效
)

func newBankCardDetector(t *testing.T) *InfoDetector {
	t.Helper()
	detector, err := NewInfoDetector(config.SensitiveInfoConfig{
		Enabled:      true,
		EnabledRules: []string{config.SensitiveInfoRuleBankCard},
	})
	require.NoError(t, err, "创建检测器失败: %v", err)
	return detector
}

func TestBankCardDetection(t *testing.T) {
	detector := newBankCardDetector(t)
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"单张带上下文", "银行卡号：" + testCardA, []string{testCardA}},
		{"分组空格", "银行卡号：4111 1111 1111 1111", []string{"4111 1111 1111 1111"}},
		{"分组横线", "信用卡 4111-1111-1111-1111 到期", []string{"4111-1111-1111-1111"}},
		{"无上下文不命中", "订单号 " + testCardA, nil},
		{"Luhn 无效不命中", "银行卡号：" + testBad, nil},
		{"超长数字串不命中", "银行卡号：" + testCardA + "123456", nil},
		{"逗号分隔两张", "卡号: " + testCardA + "," + testCardB, []string{testCardA, testCardB}},
		{"首张无效不影响紧邻有效卡", "卡号: " + testBad + "," + testCardB, []string{testCardB}},
		{"首张无效不影响空格分隔的有效卡", "卡号: " + testBad + " " + testCardB, []string{testCardB}},
		{"字母紧邻仍命中", "卡号abc" + testCardA + "xyz", []string{testCardA}},
		{"末尾多余单个数字时回退到有效终点", "银行卡号：" + testCardA + " 5", []string{testCardA}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, match := range detector.FindAll(tc.text) {
				got = append(got, match.Original)
				require.False(t, match.Rule != config.SensitiveInfoRuleBankCard, "规则 = %q", match.Rule)
				require.False(t, tc.text[match.Start:match.End] != match.Original, "偏移与原文不一致: %+v", match)
			}
			require.Falsef(t, len(got) != len(tc.want), "命中 = %q，期望 %q", got, tc.want)
			for index := range got {
				require.False(t, got[index] != tc.want[index], "命中 = %q，期望 %q", got, tc.want)
			}
		})
	}
}
