package sensitive

import (
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func newEmailDetector(t *testing.T) *InfoDetector {
	t.Helper()
	detector, err := NewInfoDetector(config.SensitiveInfoConfig{
		Enabled:      true,
		EnabledRules: []string{config.SensitiveInfoRuleEmail},
	})
	require.NoError(t, err, "创建检测器失败: %v", err)
	return detector
}

func TestEmailDetection(t *testing.T) {
	detector := newEmailDetector(t)
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"普通邮箱", "联系 alice@example.com 获取", []string{"alice@example.com"}},
		{"带加号与点", "to: first.last+tag@mail.example.co.uk.", []string{"first.last+tag@mail.example.co.uk"}},
		{"多个邮箱", "a@b.com, c@d.org", []string{"a@b.com", "c@d.org"}},
		{"斜杠分隔的两个邮箱", "a@b.com/c@d.org", []string{"a@b.com", "c@d.org"}},
		{"冒号后空格的邮箱", "email me at a@b.com: thanks", []string{"a@b.com"}},
		{"冒号后行尾的邮箱", "from a@b.com:", []string{"a@b.com"}},
		{"全角冒号后的邮箱", "邮箱 a@b.com：请查收", []string{"a@b.com"}},
		{"冒号后中文的邮箱", "邮箱a@b.com:请查收", []string{"a@b.com"}},
		{"mailto 链接", "mailto:alice@example.com", []string{"alice@example.com"}},

		{"SCP 克隆地址", "git clone git@github.com:foo/bar.git", nil},
		{"SCP 带波浪号路径", "scp a.txt deploy@example.com:~/dir", nil},
		{"SCP 绝对路径", "scp a.txt deploy@example.com:/srv/app", nil},
		{"SCP 当前目录", "rsync x user@host.example.com:.", nil},
		{"SSH URL", "git clone ssh://git@github.com/foo/bar.git", nil},
		{"HTTPS userinfo", "https://deploy@example.com/path", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, match := range detector.FindAll(tc.text) {
				got = append(got, match.Original)
				require.False(t, tc.text[match.Start:match.End] != match.Original, "偏移与原文不一致: %+v", match)
			}
			require.Falsef(t, len(got) != len(tc.want), "命中 = %q，期望 %q", got, tc.want)
			for index := range got {
				require.False(t, got[index] != tc.want[index], "命中 = %q，期望 %q", got, tc.want)
			}
		})
	}
}
