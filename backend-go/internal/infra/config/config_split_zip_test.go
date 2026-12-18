package config

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSplitSettings_LegacySingleFileMigrationAndSplitReload(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.json")
	customSkillsDir := filepath.Join(dir, "my-skills")

	// 构造旧版单文件 config.json（包含 prompts、extensions、insights）。
	legacy := Config{
		SchemaVersion:         currentConfigSchema,
		FuzzyModeEnabled:      true,
		CircuitBreakerEnabled: true,
		Insights: InsightsSettings{
			FallbackProtocol: "responses",
			Review:           InsightsReviewSettings{AutoEnabled: true, Model: "claude-test"},
			GroupChat:        InsightsGroupChatSettings{Enabled: true, IntervalMinutes: 45, DailyCallLimit: 80},
		},
		Settings: SettingsConfig{
			Schedules:     DefaultScheduleSettings(),
			AI:            DefaultGlobalAISettings(),
			ContentSafety: DefaultContentSafetyConfig(),
			Gateway:       DefaultGatewaySettings(),
			Disguise:      DisguiseSettings{AutoUpdateFromRegistry: true},
			Prompts: PromptSettings{
				ActiveVersion: "v1",
				Entries:       []PromptEntry{{Version: "v1", Content: "be concise"}},
			},
			Extensions: ExtensionsSettings{SkillsDir: customSkillsDir},
		},
	}
	for _, set := range legacy.channelSets() {
		*set.upstreams = []UpstreamConfig{}
		*set.pools = []ChannelPool{defaultChannelPool()}
		*set.loadBalance = "failover"
	}
	legacyBytes, err := json.MarshalIndent(legacy, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(configFile, legacyBytes, 0o600))

	cm, err := NewConfigManager(configFile)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })

	// 内存快照保留所有旧配置，且官方技能补齐默认值。
	require.Equal(t, "v1", cm.GetSettings().Prompts.ActiveVersion)
	require.Equal(t, customSkillsDir, cm.GetSettings().Extensions.SkillsDir)
	require.Equal(t, "claude-test", cm.GetInsightsSettings().Review.Model)
	require.Equal(t, DefaultOfficialImageModel, cm.GetOfficialSkillsSettings().GenerateImage.Model)

	// 磁盘已拆分出 .config/settings/*.json 且主 config.json 剥离旧键。
	for _, name := range splitFileNames {
		_, statErr := os.Stat(cm.splitFilePath(name))
		require.NoError(t, statErr, "拆分文件应存在: %s", name)
	}
	mainRaw, err := os.ReadFile(configFile)
	require.NoError(t, err)
	var mainDoc map[string]any
	require.NoError(t, json.Unmarshal(mainRaw, &mainDoc))
	require.NotContains(t, mainDoc, "insights")
	require.NotContains(t, mainDoc, "officialSkills")
	require.NotContains(t, mainDoc["settings"].(map[string]any), "prompts")
	require.NotContains(t, mainDoc["settings"].(map[string]any), "extensions")

	// 仅修改官方技能设置时，只更新 official-skills.json，不改动 config.json 字节。
	official := cm.GetOfficialSkillsSettings()
	official.GenerateImage.Model = "gpt-image-1"
	official.WebResearch.Mode = "deep"
	official.WebResearch.Searches = 12
	require.NoError(t, cm.UpdateOfficialSkillsSettings(official))

	mainAfter, err := os.ReadFile(configFile)
	require.NoError(t, err)
	require.Equal(t, mainRaw, mainAfter, "只修改拆分域配置时不应重写主 config.json")
	require.Equal(t, "gpt-image-1", cm.GetOfficialSkillsSettings().GenerateImage.Model)
	require.Equal(t, "deep", cm.GetOfficialSkillsSettings().WebResearch.Mode)

	// 外部直接修改拆分文件 official-skills.json，热重载应生效。
	official.WebResearch.Limit = 9
	editedSplit, err := json.MarshalIndent(official, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.splitFilePath(splitFileOfficialSkills), editedSplit, 0o600))
	require.NoError(t, cm.reloadFromDisk())
	require.Equal(t, 9, cm.GetOfficialSkillsSettings().WebResearch.Limit)

	// 稳态重启：已有完整拆分文件时，重新启动不应触发回写或生成多余备份。
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "backups")))
	mainBeforeRestart, err := os.ReadFile(configFile)
	require.NoError(t, err)
	cm2, err := NewConfigManager(configFile)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm2.Close()) })
	mainAfterRestart, err := os.ReadFile(configFile)
	require.NoError(t, err)
	require.Equal(t, mainBeforeRestart, mainAfterRestart, "稳态启动不应重写主 config.json")
	_, err = os.Stat(filepath.Join(dir, "backups"))
	require.ErrorIs(t, err, os.ErrNotExist, "稳态启动不应创建多余备份目录")
	require.Equal(t, 9, cm2.GetOfficialSkillsSettings().WebResearch.Limit)

	// 若某个拆分文件在运行期间意外缺失，热重载应报错并保留旧快照，不被默认值覆盖。
	require.NoError(t, os.Remove(cm.splitFilePath(splitFileOfficialSkills)))
	require.Error(t, cm.reloadFromDisk())
	require.Equal(t, 9, cm.GetOfficialSkillsSettings().WebResearch.Limit)
}

func TestConfigManager_GetReloadStatusTracksSplitFiles(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	before := cm.GetReloadStatus().Revision
	official := cm.GetOfficialSkillsSettings()
	official.GenerateImage.Model = "gpt-image-1"
	require.NoError(t, cm.UpdateOfficialSkillsSettings(official))
	after := cm.GetReloadStatus().Revision
	require.NotEqual(t, before, after)
}

func TestConfigZipExportAndLiveImport(t *testing.T) {
	source := newTransactionTestManager(t, "messages")
	settings := source.GetSettings()
	settings.Prompts = PromptSettings{
		ActiveVersion: "v2",
		Entries:       []PromptEntry{{Version: "v2", Content: "strict prompt"}},
	}
	settings.Network = NetworkSettings{UpstreamProxyEnabled: true, UpstreamProxyURL: "http://127.0.0.1:7890"}
	require.NoError(t, source.UpdateSettings(settings))

	insights := source.GetInsightsSettings()
	insights.GroupChat.Enabled = true
	require.NoError(t, source.UpdateInsightsSettings(insights))

	official := source.GetOfficialSkillsSettings()
	official.GenerateImage.Model = "flux-pro"
	official.WebResearch.Mode = "explore"
	official.WebResearch.Reads = 15
	require.NoError(t, source.UpdateOfficialSkillsSettings(official))

	zipData, err := source.ExportConfigZip()
	require.NoError(t, err)

	// 校验 ZIP 归档目录结构。
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	require.NoError(t, err)
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	require.ElementsMatch(t, []string{
		"config.json",
		"settings/prompts.json",
		"settings/extensions.json",
		"settings/insights.json",
		"settings/official-skills.json",
	}, names)

	// 导入到另一个正在运行的 ConfigManager，验证无需重启立即生效。
	target := newTransactionTestManager(t, "messages")
	res, err := target.ImportConfigArchive(zipData)
	require.NoError(t, err)
	require.Contains(t, res.ImportedFiles, "config.json")
	require.Contains(t, res.ImportedFiles, "settings/official-skills.json")
	require.Equal(t, "v2", target.GetSettings().Prompts.ActiveVersion)
	require.True(t, target.GetSettings().Network.UpstreamProxyEnabled)
	require.True(t, target.GetInsightsSettings().GroupChat.Enabled)
	require.Equal(t, "flux-pro", target.GetOfficialSkillsSettings().GenerateImage.Model)
	require.Equal(t, "explore", target.GetOfficialSkillsSettings().WebResearch.Mode)
	require.Equal(t, 15, target.GetOfficialSkillsSettings().WebResearch.Reads)

	// 验证支持旧版单文件 JSON 导入。
	legacyJSON, err := source.ExportConfig()
	require.NoError(t, err)
	targetLegacy := newTransactionTestManager(t, "messages")
	resLegacy, err := targetLegacy.ImportConfigArchive(legacyJSON)
	require.NoError(t, err)
	require.Equal(t, []string{"config.json"}, resLegacy.ImportedFiles)
	require.Equal(t, "flux-pro", targetLegacy.GetOfficialSkillsSettings().GenerateImage.Model)

	// 验证非法 ZIP（未知文件 / 路径穿越）拒绝导入且不污染当前快照。
	before := target.GetConfig()
	var badZip bytes.Buffer
	zw := zip.NewWriter(&badZip)
	w, err := zw.Create("../evil.json")
	require.NoError(t, err)
	_, err = w.Write([]byte(`{}`))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	_, err = target.ImportConfigArchive(badZip.Bytes())
	require.Error(t, err)
	require.True(t, IsConfigError(err))
	require.Equal(t, before.OfficialSkills, target.GetOfficialSkillsSettings())
}
