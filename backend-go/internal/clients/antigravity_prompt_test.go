package clients

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFetchAntigravityIdentity_ExtractOnlyVersionedIdentity(t *testing.T) {
	identity := "<identity>\nYou are Antigravity, designed by Google Deepmind.\nRequests use <USER_REQUEST> tags.\n</identity>"
	get := func(_ context.Context, url string) ([]byte, int, error) {
		require.Equal(t, "https://phistory.cc/captures/antigravity/1.5.26/variants/default/prompt.md", url)
		return []byte("# System Prompt\n" + identity + "\n<artifacts>do not import</artifacts>\n# Messages\nexample\n# Tools\nother"), 200, nil
	}
	actual, source, err := FetchAntigravityIdentityUsing(context.Background(), "1.5.26", get)
	require.NoError(t, err)
	require.Equal(t, identity, actual)
	require.Contains(t, source, "/1.5.26/")
}

func TestFetchAntigravityIdentity_RejectMissingInvalidAndAmbiguousArchive(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		err        error
	}{
		{name: "未收录", status: 404},
		{name: "网络失败", err: fmt.Errorf("network unavailable")},
		{name: "HTML错误页", status: 200, body: "<html>error</html>"},
		{name: "错误身份", status: 200, body: "<identity>\nYou are another agent\n</identity>"},
		{name: "嵌套内容", status: 200, body: "<identity>\nYou are Antigravity, Google Deepmind\n<tools>other</tools></identity>"},
		{name: "重复身份", status: 200, body: "<identity>x</identity><identity>y</identity>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, _, err := FetchAntigravityIdentityUsing(context.Background(), "1.5.26", func(context.Context, string) ([]byte, int, error) { return []byte(tc.body), tc.status, tc.err })
			require.Error(t, err)
			require.Empty(t, actual)
		})
	}
}
