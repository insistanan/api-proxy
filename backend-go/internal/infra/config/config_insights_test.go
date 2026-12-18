package config

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInsightsDefaults_PreserveExplicitValues(t *testing.T) {
	for _, test := range []struct {
		name  string
		raw   string
		want  InsightsSettings
		valid bool
	}{
		{"missing", "", DefaultInsightsSettings(), true},
		{"partial", `{"review":{"autoEnabled":true,"model":" claude "}}`, InsightsSettings{Review: InsightsReviewSettings{AutoEnabled: true, Model: "claude"}, GroupChat: DefaultInsightsSettings().GroupChat}, true},
		{"disabledTimer", `{"groupChat":{"timedSpeech":false}}`, InsightsSettings{GroupChat: InsightsGroupChatSettings{IntervalMinutes: 30, DailyCallLimit: 100}}, true},
		{"explicitZero", `{"groupChat":{"intervalMinutes":0}}`, InsightsSettings{GroupChat: InsightsGroupChatSettings{TimedSpeech: true, DailyCallLimit: 100}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var settings InsightsSettings
			_, err := applyInsightsDefaults(&settings, json.RawMessage(test.raw))
			require.NoError(t, err)
			require.Equal(t, test.want, settings)
			if test.valid {
				require.NoError(t, ValidateInsightsSettings(settings))
			} else {
				require.Error(t, ValidateInsightsSettings(settings))
			}
		})
	}
	for _, raw := range []string{`null`, `[]`, `{"review":null}`, `{"groupChat":null}`, `{"groupChat":{"enable":true}}`} {
		var settings InsightsSettings
		_, err := applyInsightsDefaults(&settings, json.RawMessage(raw))
		require.Error(t, err, raw)
	}
}

func TestInsightsSettings_SaveAndRejectWithoutChangingSnapshot(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	beforeChannels := cm.GetConfig().Upstream
	settings := DefaultInsightsSettings()
	settings.Review = InsightsReviewSettings{AutoEnabled: true, Model: " claude "}
	settings.FallbackProtocol = " responses "
	settings.GroupChat.Enabled = true
	require.NoError(t, cm.UpdateInsightsSettings(settings))
	settings.Review.Model = "claude"
	settings.FallbackProtocol = "responses"
	require.Equal(t, settings, cm.GetInsightsSettings())
	require.Equal(t, beforeChannels, cm.GetConfig().Upstream)
	disk, err := os.ReadFile(cm.splitFilePath(splitFileInsights))
	require.NoError(t, err)
	var saved InsightsSettings
	require.NoError(t, json.Unmarshal(disk, &saved))
	require.Equal(t, settings, saved)
	// 主 config.json 不应冗余写入已拆分的 insights 字段。
	mainDisk, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var mainDoc map[string]any
	require.NoError(t, json.Unmarshal(mainDisk, &mainDoc))
	require.NotContains(t, mainDoc, "insights")
	require.NoError(t, cm.loadConfig())
	require.Equal(t, settings, cm.GetInsightsSettings())

	invalidProtocol := settings
	invalidProtocol.FallbackProtocol = "images"
	require.Error(t, cm.UpdateInsightsSettings(invalidProtocol))
	require.Equal(t, settings, cm.GetInsightsSettings())
	for _, test := range []struct{ interval, limit int }{{4, 60}, {1441, 60}, {30, 0}, {30, 1001}} {
		invalid := settings
		invalid.GroupChat.IntervalMinutes, invalid.GroupChat.DailyCallLimit = test.interval, test.limit
		err := cm.UpdateInsightsSettings(invalid)
		require.Error(t, err)
		require.True(t, IsConfigError(err))
		require.Equal(t, settings, cm.GetInsightsSettings())
	}
}

func TestInsightsSettings_SaveFailurePreservesDiskAndSnapshot(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	before := cm.GetInsightsSettings()
	disk, err := os.ReadFile(cm.splitFilePath(splitFileInsights))
	require.NoError(t, err)
	blockTransactionBackup(t, cm)
	changed := before
	changed.GroupChat.Enabled = true
	require.Error(t, cm.UpdateInsightsSettings(changed))
	require.Equal(t, before, cm.GetInsightsSettings())
	after, err := os.ReadFile(cm.splitFilePath(splitFileInsights))
	require.NoError(t, err)
	require.Equal(t, disk, after)
}
