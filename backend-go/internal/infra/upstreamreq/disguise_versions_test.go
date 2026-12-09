package upstreamreq

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenCodeDisguise_AutoFollowAndPinnedVersion(t *testing.T) {
	disguiseMu.RLock()
	previousLatest := latestNpmOpenCodeVersion
	previousCustom := customOpenCodeVersion
	previousAuto := disguiseAutoUpdate
	disguiseMu.RUnlock()
	t.Cleanup(func() {
		disguiseMu.Lock()
		latestNpmOpenCodeVersion, customOpenCodeVersion, disguiseAutoUpdate = previousLatest, previousCustom, previousAuto
		disguiseMu.Unlock()
	})
	SetDisguiseLatestVersions("", "", "", "2.5.0")
	disguiseMu.Lock()
	customOpenCodeVersion, disguiseAutoUpdate = "", true
	disguiseMu.Unlock()
	require.Equal(t, "2.5.0", openCodeDisguiseVersion())
	SetDisguiseLatestVersions("", "", "", "")
	require.Equal(t, "2.5.0", openCodeDisguiseVersion(), "失败查询保留成功结果")
	disguiseMu.Lock()
	customOpenCodeVersion = "2.4.3"
	disguiseMu.Unlock()
	require.Equal(t, "2.4.3", openCodeDisguiseVersion(), "自定义版本优先")
	disguiseMu.Lock()
	customOpenCodeVersion, disguiseAutoUpdate = "", false
	disguiseMu.Unlock()
	require.Equal(t, defaultOpenCodeDisguiseVersion, openCodeDisguiseVersion())
}
