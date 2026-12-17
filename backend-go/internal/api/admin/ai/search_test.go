package ai

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnfinishedStage_UsesCompletedStepNotProgressText(t *testing.T) {
	for _, tc := range []struct {
		action string
		step   runStep
		stage  string
	}{
		{"install", runStepNone, "模型安装"},
		{"install", runStepModelInstalled, "已安装模型，启用"},
		{"install", runStepModelEnabled, "已启用模型，索引更新"},
		{"save", runStepNone, "设置已保存，索引更新"},
		{"build", runStepNone, "设置已保存，索引更新"},
		{"incremental", runStepNone, "增量索引更新"},
		{"full", runStepNone, "索引重建"},
	} {
		require.Equal(t, tc.stage+"失败", unfinishedStage(tc.action, tc.step, false))
		require.Equal(t, tc.stage+"已取消", unfinishedStage(tc.action, tc.step, true))
	}
}
