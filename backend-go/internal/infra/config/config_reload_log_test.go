package config

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 每分钟 resync 会重复读取同一份配置；摘要未变时不能再打印"配置已重载"，
// 只有文件真的变化（快照被重新发布）才输出。
func TestReloadFromDisk_LogsOnlyWhenSnapshotPublished(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")

	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })

	// 磁盘内容与已发布快照摘要一致：不发布、不打印。
	require.NoError(t, cm.reloadFromDisk())
	require.Empty(t, output.String(), "摘要未变时不应输出配置已重载")

	// 修改文件并重载：发布新快照，打印一次。
	changed := cm.GetConfig()
	changed.Upstream[0].Name = "renamed"
	data, err := json.Marshal(changed)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, data, 0600))
	output.Reset()
	require.NoError(t, cm.reloadFromDisk())
	require.Equal(t, 1, strings.Count(output.String(), "配置已重载"))
	require.Equal(t, "renamed", cm.GetConfig().Upstream[0].Name)
}

// applyConfigDataLocked 的返回值是重载日志的唯一依据，单测直接锁定语义。
func TestApplyConfigDataLocked_ReportsPublished(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	data, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)

	published, err := cm.applyConfigDataLocked(data)
	require.NoError(t, err)
	require.False(t, published)

	changed := cm.GetConfig()
	changed.Upstream[0].Name = "renamed"
	encoded, err := json.Marshal(changed)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, encoded, 0600))
	published, err = cm.applyConfigDataLocked(encoded)
	require.NoError(t, err)
	require.True(t, published)
}
