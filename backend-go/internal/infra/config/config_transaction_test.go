package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

// 不启动 watcher 或后台维护，确保失败后观察到的状态仅来自被测写操作。
func newTransactionTestManager(t *testing.T, kind string) *ConfigManager {
	t.Helper()
	cfg := Config{Settings: SettingsConfig{Gateway: DefaultGatewaySettings(), ContentSafety: DefaultContentSafetyConfig()}}
	cs, err := cfg.channelSetFor(kind)
	require.NoError(t, err)
	*cs.loadBalance = "failover"
	*cs.pools = []ChannelPool{defaultChannelPool(), {ID: "empty", Name: "空分组", ModelMatcher: "empty", Priority: 1}}
	*cs.upstreams = []UpstreamConfig{
		{UpstreamIdentity: UpstreamIdentity{ID: "first", PoolID: DefaultChannelPoolID, Name: "first", BaseURL: "https://first.example.com", APIKeys: []string{"k1", "k2"}, ServiceType: "openai"}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusActive, Priority: 1, MaxConcurrency: upstreamcontrol.DefaultConcurrency}},
		{UpstreamIdentity: UpstreamIdentity{ID: "second", PoolID: DefaultChannelPoolID, Name: "second", BaseURL: "https://second.example.com", APIKeys: []string{"k3"}, ServiceType: "openai"}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusActive, Priority: 2, MaxConcurrency: upstreamcontrol.DefaultConcurrency}},
	}
	cm := &ConfigManager{
		config: cfg, configFile: filepath.Join(t.TempDir(), "config.json"),
		failedKeysCache: map[string]*FailedKey{transactionFailureIdentity(): {Timestamp: time.Now(), FailureCount: 1}},
	}
	require.NoError(t, cm.SaveConfig())
	return cm
}

func blockTransactionBackup(t *testing.T, cm *ConfigManager) {
	t.Helper()
	// 首次写入没有旧文件，无备份目录；用普通文件占位使下一次提交前备份失败。
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(cm.configFile), "backups"), []byte("blocked"), 0o600))
}

var allChannelKinds = []string{"messages", "responses", "gemini", "chat", "images", "embeddings", "decisions"}

func TestExportConfigRoundTripPreservesSavedSettings(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	settings := cm.GetSettings()
	settings.Network = NetworkSettings{UpstreamProxyEnabled: true, UpstreamProxyURL: "http://127.0.0.1:7897"}
	require.NoError(t, cm.UpdateSettings(settings))

	original, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var source map[string]any
	require.NoError(t, json.Unmarshal(original, &source))
	channel := source["upstream"].([]any)[0].(map[string]any)
	source["intentRouting"] = map[string]any{"messages": map[string]any{"enabled": true}}
	dangerous := source["settings"].(map[string]any)["contentSafety"].(map[string]any)["dangerousCmd"].(map[string]any)
	dangerous["semantic"] = map[string]any{"enabled": true}
	channel["compaction"] = map[string]any{"obsolete": true}
	channel["excludeFromConversation"] = true
	channel["visionCapable"] = false
	legacy, err := json.Marshal(source)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, legacy, 0600))
	require.NoError(t, cm.loadConfig())

	// 用户保存其他设置仍保留原文件的旧字段，只有主动下载的文件跳过它。
	require.NoError(t, cm.SaveConfig())
	before, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	source = nil
	require.NoError(t, json.Unmarshal(before, &source))
	require.NotContains(t, source, "intentRouting")
	require.NotContains(t, source["settings"].(map[string]any)["contentSafety"].(map[string]any)["dangerousCmd"], "semantic")
	channel = source["upstream"].([]any)[0].(map[string]any)
	require.Contains(t, channel, "compaction")
	delete(channel, "compaction")
	// 主文件只含核心配置，完整 JSON 导出另含已拆分域配置。
	require.NotContains(t, source, "insights")
	require.NotContains(t, source, "officialSkills")
	require.NotContains(t, source["settings"].(map[string]any), "prompts")
	require.NotContains(t, source["settings"].(map[string]any), "extensions")

	exported, err := cm.ExportConfig()
	require.NoError(t, err)
	var exportedMap map[string]any
	require.NoError(t, json.Unmarshal(exported, &exportedMap))
	require.NotContains(t, exportedMap["upstream"].([]any)[0].(map[string]any), "compaction")
	require.Contains(t, exportedMap, "insights")
	require.Contains(t, exportedMap, "officialSkills")
	after, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	require.Equal(t, before, after)
	reloaded, _, err := cm.prepareCandidate(exported)
	require.NoError(t, err)
	require.Equal(t, settings.Network, reloaded.Settings.Network)
	require.Equal(t, []string{"k1", "k2"}, reloaded.Upstream[0].APIKeys)
	require.Equal(t, ChannelStatusActive, reloaded.Upstream[0].Status)
	require.True(t, reloaded.Upstream[0].ExcludeFromConversation)
	require.False(t, reloaded.Upstream[0].VisionCapable)
}

func TestRetiredSettingsMigrateAtConfigInput(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	raw, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(raw, &document))
	document["claudeCodeDisguiseEnabled"] = true
	delete(document, "clientDisguiseByProtocol")
	settings := document["settings"].(map[string]any)
	contentSafety := settings["contentSafety"].(map[string]any)
	contentSafety["credential"].(map[string]any)["userInputMode"] = "mask"
	contentSafety["credential"].(map[string]any)["toolResultMode"] = "block"
	contentSafety["credential"].(map[string]any)["toolArgumentMode"] = "audit"
	raw, err = json.Marshal(document)
	require.NoError(t, err)

	candidate, changed, err := cm.prepareCandidate(raw)
	require.NoError(t, err)
	require.True(t, changed, "退役字段应触发一次回写")
	require.Equal(t, ClientDisguiseClaudeCode, candidate.ClientDisguiseIdentity("messages"))
	require.Equal(t, ContentSafetyModeMask, candidate.Settings.ContentSafety.SensitiveData.Mode)

	encoded, err := json.Marshal(candidate)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "claudeCodeDisguiseEnabled")
	require.NotContains(t, string(encoded), "userInputMode")
	require.NotContains(t, string(encoded), "toolResultMode")
	require.NotContains(t, string(encoded), "toolArgumentMode")

	reloaded, changed, err := cm.prepareCandidate(encoded)
	require.NoError(t, err)
	require.False(t, changed, "规范化后的配置再次加载应保持幂等")
	require.Equal(t, candidate.ClientDisguiseByProtocol, reloaded.ClientDisguiseByProtocol)
	require.Equal(t, candidate.Settings.ContentSafety, reloaded.Settings.ContentSafety)

	unknown := bytes.Replace(encoded, []byte(`"credential":{`), []byte(`"credential":{"unknownLegacyField":true,`), 1)
	if _, _, err := cm.prepareCandidate(unknown); err == nil {
		t.Fatal("未知字段必须继续被拒绝")
	}
	for _, invalid := range []string{`null`, `true`, `"invalid"`} {
		invalidInput := bytes.Replace(encoded, []byte(`"credential":{`), []byte(`"credential":{"toolResultMode":`+invalid+`,`), 1)
		_, _, err := cm.prepareCandidate(invalidInput)
		require.Error(t, err)
	}

	document["clientDisguiseByProtocol"] = map[string]string{"messages": ClientDisguiseOff}
	raw, err = json.Marshal(document)
	require.NoError(t, err)
	candidate, _, err = cm.prepareCandidate(raw)
	require.NoError(t, err)
	require.Equal(t, ClientDisguiseOff, candidate.ClientDisguiseIdentity("messages"), "新版显式选择优先于旧开关")
}

// 旧版 Skills Git 仓库地址已退役：带该字段的旧配置必须能启动，并在回写时丢弃。
func TestRetiredSkillsRepoURLIsDropped(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	raw, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(raw, &document))
	document["settings"].(map[string]any)["extensions"] = map[string]any{
		"skillsDir":     "",
		"skillsRepoUrl": "https://github.com/insistanan/skills.git",
	}
	legacy, err := json.Marshal(document)
	require.NoError(t, err)

	candidate, changed, err := cm.prepareCandidate(legacy)
	require.NoError(t, err, "已退役的 skillsRepoUrl 不应阻止配置解码")
	require.True(t, changed, "退役字段应触发一次回写")
	require.Equal(t, ExtensionsSettings{}, candidate.Settings.Extensions)

	encoded, err := json.Marshal(candidate)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "skillsRepoUrl")
}

func TestSettingsPatchPreservesConcurrentCategories(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	network := NetworkSettings{UpstreamProxyURL: "http://127.0.0.1:8080", UpstreamProxyEnabled: true}
	gateway := json.RawMessage(`{"enableRequestLogs":false}`)
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, patch := range []SettingsPatch{{Network: &network}, {Gateway: &gateway}} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			results <- cm.PatchSettings(patch)
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	settings := cm.GetSettings()
	require.False(t, settings.Network != network || settings.Gateway.EnableRequestLogs, "并发分类保存丢失了其他分类的修改")
}

func TestConfigSaveRejectsExternalEditBeforeWatcher(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	before := cm.GetConfig()
	external := cloneConfig(before)
	external.Upstream[0].Name = "external"
	data, err := json.Marshal(external)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, data, 0600))
	if err := cm.SaveConfig(); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("旧快照必须报告版本冲突，得到 %v", err)
	}
	actual, err := os.ReadFile(cm.configFile)
	require.False(t, err != nil || !bytes.Equal(actual, data) || !reflect.DeepEqual(before, cm.GetConfig()), "冲突后修改了磁盘或已发布快照")
	require.NoError(t, cm.reloadFromDisk())
	require.False(t, cm.GetConfig().Upstream[0].Name != "external", "外部修改未在重载后生效")
}

func TestConfigRejectsNonObjectRoot(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	for _, input := range []string{"null", "[]", "true", ""} {
		if _, _, err := cm.prepareCandidate([]byte(input)); err == nil {
			t.Errorf("接受了非对象根节点 %q", input)
		}
	}
}

func TestChannelWritesCheckIdentityAndTombstones(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	commands := []func(string) error{
		func(id string) error { _, err := cm.RemoveChannel("messages", 0, id); return err },
		func(id string) error { return cm.SetChannelStatusFor("messages", 0, ChannelStatusSuspended, id) },
		func(id string) error { return cm.SetChannelPromotionFor("messages", 0, time.Minute, 1, id) },
		func(id string) error { return cm.AddChannelKey("messages", 0, "new", id) },
		func(id string) error { return cm.RemoveChannelKey("messages", 0, "k1", id) },
		func(id string) error { return cm.MoveChannelKeyTop("messages", 0, "k2", id) },
	}
	before := cm.GetConfig()
	for _, command := range commands {
		if err := command("stale-id"); !errors.Is(err, ErrChannelIdentityConflict) {
			t.Fatalf("旧身份未被拒绝: %v", err)
		}
	}
	require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "身份冲突改变了配置")
	if _, err := cm.RemoveChannel("messages", 0, "first"); err != nil {
		t.Fatal(err)
	}
	for _, command := range commands {
		if err := command("first"); !errors.Is(err, ErrChannelNotFound) {
			t.Fatalf("墓碑仍可修改: %v", err)
		}
	}
	if err := cm.DuplicateChannel("messages", 0); !errors.Is(err, ErrChannelNotFound) {
		t.Fatalf("墓碑仍可复制: %v", err)
	}
}

func TestChannelIDsAreUniqueAcrossProtocols(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	duplicate := *cm.GetConfig().Upstream[0].Clone()
	if _, err := cm.AddChannel("chat", duplicate); err == nil {
		t.Fatal("允许跨协议复用稳定 ID")
	}
	candidate := cm.GetConfig()
	candidate.ChatUpstream = []UpstreamConfig{duplicate}
	raw, err := json.Marshal(candidate)
	require.NoError(t, err)
	if _, _, err := cm.prepareCandidate(raw); err == nil {
		t.Fatal("热重载静默改写了重复 ID")
	}
}

func TestKeyEditsPreserveExplicitSuspension(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	require.NoError(t, cm.RemoveChannelKey("messages", 1, "k3"))
	require.False(t, cm.GetConfig().Upstream[1].Status != ChannelStatusSuspended, "删除最后一个 Key 后没有立即暂停")
	require.NoError(t, cm.AddChannelKey("messages", 1, "new"))
	if _, err := cm.UpdateChannel("messages", 1, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{APIKeys: []string{"replacement"}}}); err != nil {
		t.Fatal(err)
	}
	require.False(t, cm.GetConfig().Upstream[1].Status != ChannelStatusSuspended, "更换 Key 意外恢复了暂停状态")
	require.NoError(t, cm.reloadFromDisk())
}

func TestConfigSnapshotsAreIsolatedFromCallers(t *testing.T) {
	for _, kind := range allChannelKinds {
		t.Run("channels/"+kind, func(t *testing.T) {
			cm := newTransactionTestManager(t, kind)
			list, strategy, err := cm.GetChannelConfig(kind)
			require.NoError(t, err)
			require.False(t, len(list) != 2 || strategy != "failover", "读取了错误的渠道集合: list=%+v strategy=%s", list, strategy)
			list[0].Name = "outside"
			list[0].APIKeys[0] = "outside"
			again, _, err := cm.GetChannelConfig(kind)
			require.NoError(t, err)
			require.False(t, again[0].Name != "first" || again[0].APIKeys[0] != "k1", "返回值修改污染了配置快照: %+v", again[0])
		})
	}

	t.Run("unknown kind does not fall back to messages", func(t *testing.T) {
		cm := newTransactionTestManager(t, "messages")
		before := cm.GetConfig()
		if _, _, err := cm.GetChannelConfig("invalid"); err == nil {
			t.Fatal("未知协议必须报错，不能退回 Messages")
		}
		require.Error(t, cm.DuplicateChannel("messeges", 0), "未知渠道类型必须报错")
		require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "未知类型误写 Messages 配置")
	})

	t.Run("settings slices", func(t *testing.T) {
		cm := newTransactionTestManager(t, "messages")
		cm.config.Settings.ContentSafety.Allowlist.Entries = []string{"original"}
		cm.config.Settings.ContentSafety.CustomRules.Rules = []CustomRuleItem{{Name: "original"}}
		cm.config.Settings.Prompts.Entries = []PromptEntry{{Version: "original"}}
		cm.publishReadSnapshotLocked()
		before := cm.GetConfig()
		snapshot := cm.GetConfig()
		snapshot.Settings.ContentSafety.Allowlist.Entries[0] = "changed"
		snapshot.Settings.ContentSafety.CustomRules.Rules[0].Name = "changed"
		snapshot.Settings.Prompts.Entries[0].Version = "changed"
		snapshot.Upstream[0].APIKeys[0] = "changed"
		safety := cm.GetContentSafetyConfig()
		safety.Allowlist.Entries[0] = "changed"
		safety.CustomRules.Rules[0].Name = "changed"
		require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "修改读取快照污染运行配置")
	})
}

// 所有写操作在备份阶段失败时，内存配置、失败密钥缓存与磁盘文件都必须保持原样。
func TestChannelTransactionsKeepSnapshotOnSaveFailure(t *testing.T) {
	name := "changed"
	ops := []struct {
		name    string
		prepare func(*ConfigManager, string)
		mutate  func(*ConfigManager, string) error
	}{
		{name: "add", mutate: func(cm *ConfigManager, kind string) error {
			_, err := cm.AddChannel(kind, UpstreamConfig{UpstreamIdentity: UpstreamIdentity{Name: "new", BaseURL: "https://new.example.com", APIKeys: []string{"new-key"}, ServiceType: "openai"}})
			return err
		}},
		{name: "update", mutate: func(cm *ConfigManager, kind string) error {
			_, err := cm.UpdateChannel(kind, 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{Name: &name}})
			return err
		}},
		{name: "remove", mutate: func(cm *ConfigManager, kind string) error {
			_, err := cm.RemoveChannel(kind, 0)
			return err
		}},
		{name: "add-key", mutate: func(cm *ConfigManager, kind string) error { return cm.AddChannelKey(kind, 0, "new-key") }},
		{name: "remove-key", mutate: func(cm *ConfigManager, kind string) error { return cm.RemoveChannelKey(kind, 0, "k1") }},
		{name: "move-key-top", mutate: func(cm *ConfigManager, kind string) error { return cm.MoveChannelKeyTop(kind, 0, "k2") }},
		{name: "move-key-bottom", mutate: func(cm *ConfigManager, kind string) error { return cm.MoveAPIKeyToBottomForKind(kind, 0, "k1") }},
		{name: "reorder", mutate: func(cm *ConfigManager, kind string) error { return cm.ReorderChannels(kind, []int{1, 0}) }},
		{name: "status", mutate: func(cm *ConfigManager, kind string) error {
			return cm.SetChannelStatusFor(kind, 0, ChannelStatusSuspended)
		}},
		{name: "promotion", mutate: func(cm *ConfigManager, kind string) error { return cm.SetChannelPromotionFor(kind, 0, time.Minute, 0) }},
		{name: "duplicate", mutate: func(cm *ConfigManager, kind string) error { return cm.DuplicateChannel(kind, 0) }},
		{name: "tidy", prepare: func(cm *ConfigManager, kind string) {
			cs, _ := cm.config.channelSetFor(kind)
			(*cs.upstreams)[0].Priority = 5
		}, mutate: func(cm *ConfigManager, kind string) error { return cm.TidyProblemChannels(kind) }},
		{name: "cache-key-capability", mutate: func(cm *ConfigManager, kind string) error { return cm.MarkPromptCacheKeyUnsupported(kind, "first") }},
		{name: "reasoning-capability", mutate: func(cm *ConfigManager, kind string) error { return cm.MarkReasoningContentRequired(kind, "first") }},
		{name: "create-pool", mutate: func(cm *ConfigManager, kind string) error {
			_, err := cm.CreateChannelPool(kind, ChannelPool{Name: "new", ModelMatcher: "new"})
			return err
		}},
		{name: "update-pool", mutate: func(cm *ConfigManager, kind string) error {
			return cm.UpdateChannelPool(kind, "empty", ChannelPoolUpdate{Name: &name})
		}},
		{name: "delete-nonempty-pool", prepare: func(cm *ConfigManager, kind string) {
			cs, _ := cm.config.channelSetFor(kind)
			(*cs.upstreams)[0].PoolID = "empty"
		}, mutate: func(cm *ConfigManager, kind string) error { return cm.DeleteChannelPool(kind, "empty") }},
		{name: "pool-layout", mutate: func(cm *ConfigManager, kind string) error {
			return cm.SaveChannelPoolLayout(kind, []ChannelPoolLayout{{PoolID: DefaultChannelPoolID, ChannelIDs: []string{"second"}}, {PoolID: "empty", ChannelIDs: []string{"first"}}})
		}},
		{name: "lifecycle", prepare: func(cm *ConfigManager, kind string) {
			cs, _ := cm.config.channelSetFor(kind)
			expired := time.Now().Add(-time.Hour)
			(*cs.upstreams)[0].Temporary = true
			(*cs.upstreams)[0].TemporaryUntil = &expired
		}, mutate: func(cm *ConfigManager, _ string) error { return cm.runChannelLifecycle(time.Now(), true) }},
	}
	for _, kind := range allChannelKinds {
		for _, op := range ops {
			t.Run(kind+"/"+op.name, func(t *testing.T) {
				cm := newTransactionTestManager(t, kind)
				if op.prepare != nil {
					op.prepare(cm, kind)
					data, err := marshalCoreConfig(cm.config)
					require.NoError(t, err)
					require.NoError(t, os.WriteFile(cm.configFile, data, 0o600))
					cm.persistedDigest = configDigest(data)
				}
				before := cm.GetConfig()
				failure := *cm.failedKeysCache[transactionFailureIdentity()]
				diskBefore, err := os.ReadFile(cm.configFile)
				require.NoError(t, err)
				blockTransactionBackup(t, cm)
				err = op.mutate(cm, kind)
				require.False(t, err == nil || IsCommittedError(err), "备份失败应返回未提交错误: %v", err)
				require.True(t, strings.Contains(err.Error(), "备份当前配置失败"), "写操作没有到达备份阶段: %v", err)
				require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "提交前失败污染当前配置")
				if got := cm.failedKeysCache[transactionFailureIdentity()]; got == nil || *got != failure {
					t.Fatal("提交前失败提前清理失败密钥")
				}
				diskAfter, err := os.ReadFile(cm.configFile)
				require.False(t, err != nil || !bytes.Equal(diskBefore, diskAfter), "提交前失败改变磁盘配置: %v", err)
			})
		}
	}
}

func TestSettingsTransactionsKeepSnapshotOnSaveFailure(t *testing.T) {
	ops := []struct {
		name   string
		mutate func(*ConfigManager) error
	}{
		{"fuzzy", func(cm *ConfigManager) error { return cm.SetFuzzyModeEnabled(true) }},
		{"fuzzy-protocol", func(cm *ConfigManager) error { return cm.SetFuzzyModeForProtocol("responses", true) }},
		{"circuit", func(cm *ConfigManager) error { return cm.SetCircuitBreakerEnabled(false) }},
		{"circuit-protocol", func(cm *ConfigManager) error { return cm.SetCircuitBreakerForProtocol("chat", false) }},
		{"claude-disguise", func(cm *ConfigManager) error {
			return cm.SetClientDisguiseIdentity("messages", ClientDisguiseClaudeCode)
		}},
		{"codex-disguise", func(cm *ConfigManager) error { return cm.SetClientDisguiseIdentity("responses", ClientDisguiseCodex) }},
		{"network", func(cm *ConfigManager) error {
			return cm.UpdateNetworkSettings(NetworkSettings{UpstreamProxyEnabled: true, UpstreamProxyURL: "http://127.0.0.1:7897"})
		}},
		{"settings", func(cm *ConfigManager) error {
			settings := cm.GetSettings()
			settings.Network.UpstreamProxyEnabled = true
			return cm.UpdateSettings(settings)
		}},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			cm := newTransactionTestManager(t, "messages")
			before := cm.GetConfig()
			blockTransactionBackup(t, cm)
			if err := op.mutate(cm); err == nil || IsCommittedError(err) {
				t.Fatalf("应返回未提交错误: %v", err)
			}
			require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "设置保存失败污染当前配置")
		})
	}
}

func TestInvalidPoolReloadKeepsPublishedSnapshot(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	before := cm.GetConfig()
	for _, kind := range allChannelKinds {
		t.Run(kind, func(t *testing.T) {
			candidate := cm.GetConfig()
			set, err := candidate.channelSetFor(kind)
			require.NoError(t, err)
			// 普通分组不能占用兜底分组的 * 规则。
			*set.pools = append(*set.pools, ChannelPool{ID: "broken", Name: "broken", ModelMatcher: "*"})
			data, err := json.Marshal(candidate)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(cm.configFile, data, 0o600))
			require.Error(t, cm.reloadFromDisk(), "无效分组必须阻止候选发布")
			require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "分组校验失败污染当前配置")
		})
	}
}

// 删除占位只落盘身份字段，图片能力迁移必须跳过它们，否则每次启动都会
// 判定待迁移、写回、再被墓碑序列化剥离，形成启动日志与磁盘写入的循环。
func TestVisionMigrationSkipsDeletedTombstones(t *testing.T) {
	rawOld := []byte(`{
		"fuzzyModeEnabled": true,
		"settings": {"contentSafety": {}},
		"responsesUpstream": [
			{"id": "live", "name": "live", "status": "active", "priority": 1},
			{"id": "gone", "name": "gone", "status": "deleted", "priority": 2}
		]
	}`)
	var candidate Config
	require.NoError(t, json.Unmarshal(rawOld, &candidate))
	for _, set := range candidate.channelSets() {
		*set.loadBalance = "failover"
		*set.pools = []ChannelPool{defaultChannelPool()}
		for index := range *set.upstreams {
			(*set.upstreams)[index].PoolID = DefaultChannelPoolID
		}
	}

	needSave, err := applyConfigDefaultsTo(&candidate, rawOld)
	require.NoError(t, err)
	require.True(t, needSave, "在线渠道缺少图片能力字段时应迁移")
	require.True(t, candidate.ResponsesUpstream[0].VisionCapable, "在线渠道应默认启用图片理解")
	require.False(t, candidate.ResponsesUpstream[1].VisionCapable, "删除占位不应写入图片能力")

	// 第二次加载：墓碑仍缺字段（只落盘 4 字段），但迁移必须已经稳定，不能再次要求保存。
	saved, err := json.Marshal(candidate)
	require.NoError(t, err)
	again := cloneConfig(candidate)
	needSave, err = applyConfigDefaultsTo(&again, saved)
	require.NoError(t, err)
	require.False(t, needSave, "第二次加载不应再次触发迁移写入")
}

func TestVisionDefaults_PreserveExplicitSettingsAndSkipDeletedChannels(t *testing.T) {
	for _, kind := range []string{"responses", "gemini"} {
		t.Run(kind, func(t *testing.T) {
			raw := []byte(`{"fuzzyModeEnabled":true,"settings":{"contentSafety":{}},"` + kind + `Upstream":[
				{"id":"default","status":"active"},
				{"id":"off","status":"active","visionCapable":false},
				{"id":"layer","status":"active","visionLayerEnabled":true,"visionLayerChannelId":"vision"},
				{"id":"gone","status":"deleted"}
			]}`)
			var candidate Config
			require.NoError(t, json.Unmarshal(raw, &candidate))
			for _, set := range candidate.channelSets() {
				*set.loadBalance = "failover"
				*set.pools = []ChannelPool{defaultChannelPool()}
				for index := range *set.upstreams {
					(*set.upstreams)[index].PoolID = DefaultChannelPoolID
				}
			}
			changed, err := applyConfigDefaultsTo(&candidate, raw)
			require.NoError(t, err)
			require.True(t, changed)
			set, err := candidate.channelSetFor(kind)
			require.NoError(t, err)
			channels := *set.upstreams
			require.True(t, channels[0].VisionCapable)
			require.False(t, channels[1].VisionCapable)
			require.False(t, channels[2].VisionCapable)
			require.True(t, channels[2].VisionLayerEnabled)
			require.Equal(t, "vision", channels[2].VisionLayerChannelID)
			require.False(t, channels[3].VisionCapable)
			saved, err := json.Marshal(candidate)
			require.NoError(t, err)
			again := cloneConfig(candidate)
			changed, err = applyConfigDefaultsTo(&again, saved)
			require.NoError(t, err)
			require.False(t, changed, "第二次加载不应重复迁移")
		})
	}
}

func TestPromotionConsumptionDoesNotRequireDiskWrite(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	cm.config.Upstream[0].PromotionCount = 3
	blockTransactionBackup(t, cm)
	cm.ConsumePromotionCount(0, "messages")
	require.False(t, cm.GetConfig().Upstream[0].PromotionCount != 2, "促销次数应在内存中消费，不依赖配置备份")
}

// 删除渠道先落盘墓碑再清理失败密钥；墓碑只保留身份字段，索引稳定。
func TestChannelRemovalCommitsTombstoneBeforeCleanup(t *testing.T) {
	for _, kind := range []string{"messages", "responses", "gemini", "chat", "images"} {
		t.Run(kind, func(t *testing.T) {
			cm := newTransactionTestManager(t, kind)
			removed, err := cm.RemoveChannel(kind, 0)
			require.False(t, err != nil || removed == nil || removed.ID != "first", "删除失败: %v", err)
			require.False(t, cm.failedKeysCache[transactionFailureIdentity()] != nil, "提交成功未清理失败密钥")
			raw, err := os.ReadFile(cm.configFile)
			require.NoError(t, err)
			var persisted Config
			require.NoError(t, json.Unmarshal(raw, &persisted))
			cs, err := persisted.channelSetFor(kind)
			require.False(t, err != nil || (*cs.upstreams)[0].Status != ChannelStatusDeleted, "删除结果未落盘: %v", err)
			if kind != "messages" {
				return
			}
			var doc map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &doc))
			var upstreams []map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(doc["upstream"], &upstreams))
			var tombstone map[string]json.RawMessage
			for _, entry := range upstreams {
				var status string
				if err := json.Unmarshal(entry["status"], &status); err == nil && status == ChannelStatusDeleted {
					tombstone = entry
					break
				}
			}
			require.False(t, tombstone == nil, "删除占位未落盘")
			require.False(t, len(tombstone) != 4, "墓碑字段应为 id/name/priority/status，实际 %d 个: %v", len(tombstone), tombstone)
			for _, key := range []string{"id", "name", "priority", "status"} {
				if _, ok := tombstone[key]; !ok {
					t.Fatalf("墓碑缺少字段 %s", key)
				}
			}
		})
	}
}

func TestMigrationSaveFailureKeepsPublishedSnapshot(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	before := cm.GetConfig()
	blockTransactionBackup(t, cm)
	// 旧格式必须补全默认设置并回写；失败时不应提前发布迁移候选。
	require.NoError(t, os.WriteFile(cm.configFile, []byte(`{"upstream":[]}`), 0o600))
	require.Error(t, cm.reloadFromDisk(), "迁移回写应失败")
	require.True(t, reflect.DeepEqual(before, cm.GetConfig()), "迁移回写失败提前发布候选")
}

func transactionFailureIdentity() string {
	channel := UpstreamConfig{UpstreamIdentity: UpstreamIdentity{BaseURL: "https://first.example.com", ServiceType: "openai"}}
	return channel.RequestIdentity("k1").Fingerprint()
}

func TestKeyFailuresUseActualUpstreamIdentity(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	cm.keyRecoveryTime = time.Hour
	first := cm.GetConfig().Upstream[0]
	cm.MarkKeyAsFailed(&first, "k1", "test")
	key, err := cm.GetNextAPIKey(&first, nil, "test")
	require.False(t, err != nil || key != "k2", "失败身份未被避开: key=%s err=%v", key, err)
	other := first
	other.BaseURL = "https://other.example.com"
	key, err = cm.GetNextAPIKey(&other, nil, "test")
	require.False(t, err != nil || key != "k1", "另一地址被错误隔离: key=%s err=%v", key, err)
	other = first
	other.ServiceType = "gemini"
	other.upstreamProtocol = "gemini"
	key, err = cm.GetNextAPIKey(&other, nil, "test")
	require.False(t, err != nil || key != "k1", "另一协议被错误隔离: key=%s err=%v", key, err)
	other.APIKeys = []string{"k1"}
	if _, err = cm.GetNextAPIKey(&other, map[string]bool{"k1": true}, "test"); err == nil {
		t.Fatal("单 Key 必须遵守请求内排除")
	}
}
