package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfigCommit_OnlyPublishReplacedFiles(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		writes                  map[string]bool
		channel, prompt, source string
	}{
		{"主文件未替换", map[string]bool{"": false, splitFilePrompts: true, splitFileOfficialSkills: false}, "old", "next", "old"},
		{"主文件已替换", map[string]bool{"": true, splitFilePrompts: false, splitFileOfficialSkills: false}, "next", "old", "old"},
		{"仅拆分文件", map[string]bool{splitFilePrompts: true, splitFileOfficialSkills: false}, "old", "next", "old"},
		{"全部提交", map[string]bool{"": true, splitFilePrompts: true, splitFileOfficialSkills: true}, "next", "next", "next"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var prev Config
			prev.ChatUpstream = []UpstreamConfig{{UpstreamIdentity: UpstreamIdentity{APIKeys: []string{"old"}}}}
			prev.Settings.Prompts.Entries = []PromptEntry{{Content: "old"}}
			prev.OfficialSkills.WebResearch.Channels = []string{"old"}
			candidate := cloneConfig(prev)
			if _, planned := tc.writes[""]; planned {
				candidate.ChatUpstream[0].APIKeys[0] = "next"
			}
			candidate.Settings.Prompts.Entries[0].Content = "next"
			candidate.OfficialSkills.WebResearch.Channels[0] = "next"
			published := buildCommittedSnapshot(prev, candidate, tc.writes)
			require.Equal(t, tc.channel, published.ChatUpstream[0].APIKeys[0])
			require.Equal(t, tc.prompt, published.Settings.Prompts.Entries[0].Content)
			require.Equal(t, tc.source, published.OfficialSkills.WebResearch.Channels[0])
			published.ChatUpstream[0].APIKeys[0] = "changed"
			published.Settings.Prompts.Entries[0].Content = "changed"
			published.OfficialSkills.WebResearch.Channels[0] = "changed"
			require.Equal(t, "old", prev.ChatUpstream[0].APIKeys[0])
			require.Equal(t, "old", prev.Settings.Prompts.Entries[0].Content)
			require.Equal(t, "old", prev.OfficialSkills.WebResearch.Channels[0])
		})
	}
}

func TestConfigCommit_RuntimePromotionSkipsUnchangedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cm := &ConfigManager{configFile: path}
	require.NoError(t, cm.loadConfig())
	added, err := cm.AddChannel("chat", UpstreamConfig{UpstreamIdentity: UpstreamIdentity{
		Name: "example", BaseURL: "https://example.com", APIKeys: []string{"example"},
	}})
	require.NoError(t, err)
	before, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, cm.SetChannelPromotionFor("chat", added.Index, 0, 2, added.ID))
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
	require.Equal(t, 2, cm.GetConfig().ChatUpstream[added.Index].PromotionCount)
	// 无文件改动也必须核对外部修订，不能在旧基线上发布新的促销。
	require.NoError(t, os.WriteFile(path, []byte(`{}`), 0600))
	require.ErrorIs(t, cm.SetChannelPromotionFor("chat", added.Index, 0, 3, added.ID), ErrConfigConflict)
	require.Equal(t, 2, cm.GetConfig().ChatUpstream[added.Index].PromotionCount)
}

func TestConfigCommit_KeepExplicitValuesOnReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := `{"settings":{"gateway":{"historyCacheMB":0,"enableRequestLogs":false},"disguise":{"autoUpdateFromRegistry":false,"codexVersion":""},"schedules":{"chatJitterPercent":0,"fingerprint":{"enabled":false,"protocols":[]}}}}`
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0o600))
	t.Setenv("ENABLE_REQUEST_LOGS", "true")
	t.Setenv("CODEX_DISGUISE_VERSION", "1.2.3")
	cm := &ConfigManager{configFile: path}
	require.NoError(t, cm.loadConfig())
	env := DefaultEnvConfig().WithSettings(cm)
	require.Equal(t, 600, env.Current().HighReasoningHeaderTimeout)
	for _, value := range []string{"-1", "1", "29", "901", "30.5", "null"} {
		invalid := json.RawMessage(`{"highReasoningHeaderTimeout":` + value + `}`)
		require.Error(t, cm.PatchSettings(SettingsPatch{Gateway: &invalid}), value)
	}
	patch := json.RawMessage(`{"highReasoningHeaderTimeout":900}`)
	require.NoError(t, cm.PatchSettings(SettingsPatch{Gateway: &patch}))
	require.Equal(t, 900, env.Current().HighReasoningHeaderTimeout)
	patch = json.RawMessage(`{"highReasoningHeaderTimeout":0}`)
	require.NoError(t, cm.PatchSettings(SettingsPatch{Gateway: &patch}))
	require.Zero(t, env.Current().HighReasoningHeaderTimeout)
	patch = json.RawMessage(`{"logRetentionDays":5}`)
	require.NoError(t, cm.PatchSettings(SettingsPatch{Gateway: &patch}))
	patch = json.RawMessage(`{"historyCacheMB":null}`)
	require.Error(t, cm.PatchSettings(SettingsPatch{Gateway: &patch}))
	before, err := os.Stat(path)
	require.NoError(t, err)
	t.Setenv("ENABLE_REQUEST_LOGS", "invalid")
	restarted := &ConfigManager{configFile: path}
	require.NoError(t, restarted.loadConfig())
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
	settings := restarted.GetSettings()
	require.Equal(t, 5, settings.Gateway.LogRetentionDays)
	require.Zero(t, settings.Gateway.HighReasoningHeaderTimeout)
	require.Zero(t, settings.Gateway.HistoryCacheMB)
	require.False(t, settings.Gateway.EnableRequestLogs)
	require.False(t, settings.Disguise.AutoUpdateFromRegistry)
	require.Empty(t, settings.Disguise.CodexVersion)
	require.Zero(t, settings.Schedules.ChatJitterPercent)
	require.False(t, settings.Schedules.Fingerprint.Enabled)
	require.Equal(t, []string{}, settings.Schedules.Fingerprint.Protocols)
}

// 故障注入：模拟指标库在主文件替换后拒绝写入。
type failingHistoryStore struct {
	failure error
	chat    map[string][]string
}

func (s *failingHistoryStore) LoadHistoricalKeys(kind string) (map[string][]string, error) {
	if kind == "chat" {
		return s.chat, nil
	}
	return nil, nil
}

func (s *failingHistoryStore) SaveHistoricalKeys(kind, id string, keys []string) error {
	if kind != "chat" {
		return errors.New("历史记录写入了错误的协议")
	}
	if s.failure != nil {
		return s.failure
	}
	s.chat[id] = slices.Clone(keys)
	return nil
}

func (s *failingHistoryStore) DeleteHistoricalKeys(kind, id string) error {
	if kind != "chat" {
		return errors.New("历史记录从错误的协议删除")
	}
	delete(s.chat, id)
	return nil
}

func TestConfigCommit_RecoverPendingHistoryWithoutMergingStaleKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cm := &ConfigManager{configFile: path}
	require.NoError(t, cm.loadConfig())
	store := &failingHistoryStore{chat: make(map[string][]string)}
	cm.SetHistoricalKeyStore(store)
	require.NoError(t, cm.SyncHistoricalKeys())
	added, err := cm.AddChannel("chat", UpstreamConfig{UpstreamIdentity: UpstreamIdentity{
		Name: "example", BaseURL: "https://example.com", APIKeys: []string{"first"},
	}})
	require.NoError(t, err)
	store.failure = errors.New("指标库写入中断")
	var patch UpstreamUpdate
	patch.APIKeys = []string{"second"}
	_, err = cm.UpdateChannel("chat", added.Index, patch)
	require.ErrorIs(t, err, store.failure)
	require.True(t, IsCommittedError(err))
	pending := cm.readSnapshot()
	require.True(t, pending.config.HistoricalKeysPending)
	readDisk := func() Config {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var disk Config
		require.NoError(t, json.Unmarshal(data, &disk))
		return disk
	}
	disk := readDisk()
	require.True(t, disk.HistoricalKeysPending)
	require.Equal(t, []string{"first"}, disk.ChatUpstream[added.Index].HistoricalAPIKeys)
	store.chat[added.ID] = []string{"stale"}
	store.failure = nil
	restarted := &ConfigManager{configFile: path}
	require.NoError(t, restarted.loadConfig())
	restarted.SetHistoricalKeyStore(store)
	require.NoError(t, restarted.SyncHistoricalKeys())
	require.Equal(t, []string{"first"}, store.chat[added.ID])
	require.False(t, restarted.GetConfig().HistoricalKeysPending)
	require.Equal(t, []string{"first"}, restarted.GetConfig().ChatUpstream[added.Index].HistoricalAPIKeys)
	disk = readDisk()
	require.False(t, disk.HistoricalKeysPending)
	require.Empty(t, disk.ChatUpstream[added.Index].HistoricalAPIKeys)
	require.Equal(t, []string{"second"}, disk.ChatUpstream[added.Index].APIKeys)
	_, err = restarted.RemoveChannel("chat", added.Index, added.ID)
	require.NoError(t, err)
	require.Empty(t, store.chat)
	require.Equal(t, []string{"first"}, pending.config.ChatUpstream[added.Index].HistoricalAPIKeys)
}
