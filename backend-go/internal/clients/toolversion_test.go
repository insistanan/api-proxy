package clients

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFetchAntigravityLatestVersionUsing(t *testing.T) {
	get := func(_ context.Context, url string) ([]byte, int, error) {
		require.Equal(t, antigravityReleaseURL, url)
		return []byte(`{"tag_name":"v1.5.27","draft":false,"prerelease":false}`), 200, nil
	}

	version, err := FetchAntigravityLatestVersionUsing(context.Background(), get)
	require.Empty(t, err)
	require.Equal(t, "1.5.27", version)

	t.Run("HTTP错误", func(t *testing.T) {
		getErr := func(_ context.Context, _ string) ([]byte, int, error) {
			return nil, 503, nil
		}
		version, err := FetchAntigravityLatestVersionUsing(context.Background(), getErr)
		require.Empty(t, version)
		require.Contains(t, err, "HTTP 503")
	})

	t.Run("无稳定版本", func(t *testing.T) {
		getEmpty := func(_ context.Context, _ string) ([]byte, int, error) {
			return []byte(`{"tag_name":""}`), 200, nil
		}
		version, err := FetchAntigravityLatestVersionUsing(context.Background(), getEmpty)
		require.Empty(t, version)
		require.Contains(t, err, "缺少稳定版本号")
	})
	for _, body := range []string{`invalid`, `{"tag_name":"01.5.9"}`, `{"tag_name":"1.5.28","prerelease":true}`, `{"tag_name":"1.5.28","draft":true}`} {
		t.Run(body, func(t *testing.T) {
			version, err := FetchAntigravityLatestVersionUsing(context.Background(), func(context.Context, string) ([]byte, int, error) { return []byte(body), 200, nil })
			require.Empty(t, version)
			require.NotEmpty(t, err)
		})
	}
}

func TestAntigravityToolVersion_UsesAgyAndOfficialRelease(t *testing.T) {
	previousProbe, previousGet := toolVersionProbeLocal, toolVersionHTTPGet
	t.Cleanup(func() { toolVersionProbeLocal, toolVersionHTTPGet = previousProbe, previousGet })
	toolVersionProbeLocal = func(_ context.Context, tool string) (string, string) {
		require.Equal(t, "agy", tool)
		return "1.5.26", ""
	}
	toolVersionHTTPGet = func(_ context.Context, url string) ([]byte, int, error) {
		require.Equal(t, antigravityReleaseURL, url)
		return []byte(`{"tag_name":"1.5.27"}`), 200, nil
	}
	result, err := GetToolVersion(context.Background(), "antigravity", true)
	require.NoError(t, err)
	require.Equal(t, "antigravity", result.Tool)
	require.Equal(t, "1.5.26", result.Current)
	require.Equal(t, "1.5.27", result.Latest)
	require.Empty(t, result.CurrentError)
	require.Empty(t, result.LatestError)
	require.Contains(t, result.InstallCmd, "antigravity.google/cli/install.")
}
