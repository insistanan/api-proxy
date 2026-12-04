package clients

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFetchAntigravityLatestVersionUsing(t *testing.T) {
	// 模拟 changelog 页面：锚点乱序出现、包含非法版本片段，应取最高合法版本。
	fakeHTML := `<!doctype html><html><body>
		<nav><a href="#rel-hub-2.38.0">v2.38.0</a></nav>
		<nav><a href="#rel-cli-1.5.9">v1.5.9</a></nav>
		<section><a href="#rel-cli-1.5.16">v1.5.16</a><p>September 15, 2026</p></section>
		<section><a href="#rel-cli-1.5.21">v1.5.21</a><p>November 2, 2026</p></section>
		<section><a href="#rel-cli-01.5.9">bad</a></section>
		<nav><a href="#rel-cli-1.5.10">v1.5.10</a></nav>
	</body></html>`
	get := func(_ context.Context, url string) ([]byte, int, error) {
		require.Equal(t, antigravityChangelogURL, url)
		return []byte(fakeHTML), 200, nil
	}

	version, err := FetchAntigravityLatestVersionUsing(context.Background(), get)
	require.Empty(t, err)
	// 01.5.9 为非法版本（前导零），未通过伪装版本校验被跳过；合法最高为 1.5.21。
	require.Equal(t, "1.5.21", version)

	t.Run("HTTP错误", func(t *testing.T) {
		getErr := func(_ context.Context, _ string) ([]byte, int, error) {
			return nil, 503, nil
		}
		version, err := FetchAntigravityLatestVersionUsing(context.Background(), getErr)
		require.Empty(t, version)
		require.Contains(t, err, "HTTP 503")
	})

	t.Run("无CLI锚点", func(t *testing.T) {
		getEmpty := func(_ context.Context, _ string) ([]byte, int, error) {
			return []byte("<html><body>no anchors</body></html>"), 200, nil
		}
		version, err := FetchAntigravityLatestVersionUsing(context.Background(), getEmpty)
		require.Empty(t, version)
		require.Contains(t, err, "未找到 CLI 版本锚点")
	})
}
