package config

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIKeyNames_UpdatePersistCloneAndClear(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	names := map[string]string{"k1": "  主账号  ", "k2": "备用", "removed": "无效"}
	_, err := cm.UpdateChannel("messages", 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{APIKeyNames: names}})
	require.NoError(t, err)
	names["k1"] = "外部修改"
	previous := cm.GetConfig().Upstream[0]
	require.Equal(t, map[string]string{"k1": "主账号", "k2": "备用"}, previous.APIKeyNames)
	cloned := previous.Clone()
	cloned.APIKeyNames["k1"] = "副本修改"
	require.Equal(t, "主账号", previous.APIKeyNames["k1"])
	require.Equal(t, previous.APIKeyNames, ChannelToDTO(&previous, 0).APIKeyNames)
	_, err = cm.UpdateChannel("messages", 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{APIKeys: []string{"k2", "k1"}}})
	require.NoError(t, err)
	require.Equal(t, previous.APIKeyNames, cm.GetConfig().Upstream[0].APIKeyNames)
	require.NoError(t, cm.RemoveChannelKey("messages", 0, "k1"))
	require.Equal(t, map[string]string{"k2": "备用"}, cm.GetConfig().Upstream[0].APIKeyNames)
	require.Equal(t, "主账号", previous.APIKeyNames["k1"])
	data, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var persisted Config
	require.NoError(t, json.Unmarshal(data, &persisted))
	require.Equal(t, map[string]string{"k2": "备用"}, persisted.Upstream[0].APIKeyNames)
	var update UpstreamUpdate
	require.NoError(t, json.Unmarshal([]byte(`{"apiKeyNames":{}}`), &update))
	_, err = cm.UpdateChannel("messages", 0, update)
	require.NoError(t, err)
	require.Empty(t, cm.GetConfig().Upstream[0].APIKeyNames)
}
