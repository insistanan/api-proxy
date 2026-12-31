package config

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIgnore429_PartialUpdate(t *testing.T) {
	var channel UpstreamConfig
	require.NoError(t, json.Unmarshal([]byte(`{"name":"test"}`), &channel))
	require.False(t, channel.Ignore429)
	for _, tc := range []struct {
		patch string
		want  bool
	}{
		{`{"ignore429":true}`, true},
		{`{"lowQuality":true}`, true},
		{`{"ignore429":false}`, false},
	} {
		var patch UpstreamUpdate
		require.NoError(t, json.Unmarshal([]byte(tc.patch), &patch))
		_, err := applyChannelOpsUpdates(&channel, patch)
		require.NoError(t, err)
		require.Equal(t, tc.want, ChannelToDTO(&channel, 0).Ignore429)
		raw, err := json.Marshal(channel)
		require.NoError(t, err)
		var restored UpstreamConfig
		require.NoError(t, json.Unmarshal(raw, &restored))
		require.Equal(t, tc.want, restored.Ignore429)
	}
}

func TestConfigSnapshot_CommitIsolatesInputsAndPriorVersions(t *testing.T) {
	cm, err := NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })
	var input UpstreamConfig
	input.Name = "example"
	input.BaseURL = "https://example.com"
	input.APIKeys = []string{"initial"}
	input.ExtraParams = map[string]string{"seed": "1"}
	_, err = cm.AddChannel("chat", input)
	require.NoError(t, err)
	first := cm.readSnapshot()
	input.APIKeys[0] = "modified"
	input.ExtraParams["seed"] = "2"
	until := time.Now().Add(time.Hour)
	patch := UpstreamUpdate{}
	patch.APIKeys = []string{"new"}
	patch.PromotionUntil = &until
	patch.ExtraParams = map[string]string{"seed": "3"}
	_, err = cm.UpdateChannel("chat", 0, patch)
	require.NoError(t, err)
	wantUntil := until
	until = time.Time{}
	patch.APIKeys[0] = "modified"
	patch.ExtraParams["seed"] = "4"
	second := cm.readSnapshot()
	require.Equal(t, []string{"initial"}, first.config.ChatUpstream[0].APIKeys)
	require.Equal(t, "1", first.config.ChatUpstream[0].ExtraParams["seed"])
	require.Nil(t, first.config.ChatUpstream[0].PromotionUntil)
	require.Equal(t, []string{"new"}, second.config.ChatUpstream[0].APIKeys)
	require.Equal(t, []string{"initial"}, second.config.ChatUpstream[0].HistoricalAPIKeys)
	require.Equal(t, "3", second.config.ChatUpstream[0].ExtraParams["seed"])
	require.Equal(t, &wantUntil, second.config.ChatUpstream[0].PromotionUntil)
	safety := cm.GetContentSafetyConfig()
	safety.Allowlist.Entries = []string{"original"}
	require.NoError(t, cm.PatchSettings(SettingsPatch{ContentSafety: &safety}))
	safety.Allowlist.Entries[0] = "modified"
	require.Equal(t, []string{"original"}, cm.GetContentSafetyConfig().Allowlist.Entries)
}

func TestConfigSnapshot_DiskAndExportDoNotAlterPublishedChannels(t *testing.T) {
	until := time.Now().Add(time.Hour)
	var cfg Config
	cfg.ChatUpstream = make([]UpstreamConfig, 3)
	cfg.ChatUpstream[0].PromotionCount = 5
	cfg.ChatUpstream[0].PromotionUntil = &until
	cfg.ChatUpstream[1].PromotionUntil = &until
	cfg.ChatUpstream[1].HistoricalAPIKeys = []string{"old"}
	cfg.ChatUpstream[2].PromotionCount = 1
	cfg.Settings.ContentSafety.Allowlist.Entries = []string{"entry"}
	cm := &ConfigManager{config: cfg}
	cm.publishReadSnapshotLocked()
	export := cm.prepareExportSnapshot()
	require.Zero(t, export.ChatUpstream[0].PromotionCount)
	require.Nil(t, export.ChatUpstream[0].PromotionUntil)
	require.Equal(t, &until, export.ChatUpstream[1].PromotionUntil)
	require.Equal(t, []string{"old"}, export.ChatUpstream[1].HistoricalAPIKeys)
	require.Zero(t, export.ChatUpstream[2].PromotionCount)
	disk := cm.readSnapshot().config
	require.True(t, stripRuntimeChannelFields(&disk, true))
	clearAllowlistEntriesForDisk(&disk)
	require.Nil(t, disk.ChatUpstream[1].HistoricalAPIKeys)
	require.False(t, stripRuntimeChannelFields(&disk, true))
	published := cm.GetConfig()
	require.Equal(t, 5, published.ChatUpstream[0].PromotionCount)
	require.Equal(t, &until, published.ChatUpstream[0].PromotionUntil)
	require.Equal(t, []string{"old"}, published.ChatUpstream[1].HistoricalAPIKeys)
	require.Equal(t, 1, published.ChatUpstream[2].PromotionCount)
	require.Equal(t, []string{"entry"}, published.Settings.ContentSafety.Allowlist.Entries)
}

func TestChannelSnapshot_RoutingAndCleanupSurviveReload(t *testing.T) {
	data := []byte(`{
		"schemaVersion":1,
		"chatPools":[{"id":"short","name":"short","modelMatcher":"test"},{"id":"long","name":"long","modelMatcher":"test-large"}],
		"chatUpstream":[
			{"id":"removed","status":"deleted","priority":1,"apiKeys":["stale"],"poolId":"long"},
			{"id":"empty","status":"active","priority":1,"baseUrl":"https://example.com","poolId":"long"},
			{"id":"last","status":"active","priority":9,"baseUrl":"https://example.com","poolId":"long","apiKeys":["a"]},
			{"id":"first","status":"active","priority":2,"baseUrl":"https://example.com","poolId":"long","apiKeys":["b"],
			 "disabledBaseUrls":["https://old.example.com"],"disabledApiKeys":["stale"],"apiKeyNames":{"stale":"old","b":"  selected  "}},
			{"id":"fallback","status":"active","baseUrl":"https://example.com","apiKeys":["c"]}
		]}`)
	cfg, changed, _, err := prepareCandidate(data, nil, false)
	require.NoError(t, err)
	require.True(t, changed)
	require.Empty(t, cfg.ChatUpstream[0].APIKeys)
	require.Empty(t, cfg.ChatUpstream[0].PoolID)
	require.Equal(t, ChannelStatusSuspended, cfg.ChatUpstream[1].Status)
	require.NotNil(t, ChannelToDTO(&cfg.ChatUpstream[1], 1).APIKeys)
	require.Equal(t, 2, cfg.ChatUpstream[3].Priority)
	require.Empty(t, cfg.ChatUpstream[3].DisabledBaseURLs)
	require.Empty(t, cfg.ChatUpstream[3].DisabledAPIKeys)
	require.Equal(t, map[string]string{"b": "selected"}, cfg.ChatUpstream[3].APIKeyNames)
	main, err := marshalCoreConfig(cfg)
	require.NoError(t, err)
	require.NotContains(t, string(main), "stale")
	cfg, changed, _, err = prepareCandidate(main, nil, false)
	require.NoError(t, err)
	require.False(t, changed)
	cm := &ConfigManager{config: cfg}
	cm.publishReadSnapshotLocked()
	_, slots, err := cm.SelectSchedulablePools("chat", "TEST-large", "")
	require.NoError(t, err)
	require.Len(t, slots, 2)
	require.Len(t, slots[0], 3)
	require.Equal(t, []int{1, 3, 2}, []int{slots[0][0].Index, slots[0][1].Index, slots[0][2].Index})
	for model, expected := range map[string]int{"TEST-large": 3, "test": 4, "other": 4} {
		upstream, index, err := cm.CurrentChannelForModel("chat", model)
		require.NoError(t, err)
		require.Equal(t, expected, index)
		require.Equal(t, cfg.ChatUpstream[index].ID, upstream.ID)
	}
	_, _, err = cm.CurrentChannelForModel("chat", "free")
	require.Error(t, err)
}

func TestChannelSnapshot_ExplicitPoolAndFreeModelsStayIsolated(t *testing.T) {
	cfg, _, _, err := prepareCandidate([]byte(`{
		"schemaVersion":1,"freeChannels":{"kilo":{"enabled":true,"models":["sample"]}},
		"chatPools":[{"id":"other","name":"other","modelMatcher":"example"}],
		"chatUpstream":[{"id":"paused","baseUrl":"https://example.com","status":"suspended","poolId":"other"},
		{"id":"builtin-kilo-chat","builtinProvider":"kilo"}]
	}`), nil, false)
	require.NoError(t, err)
	cm := &ConfigManager{config: cfg}
	cm.publishReadSnapshotLocked()
	route, slots, err := cm.SelectSchedulablePools("chat", "unmatched", "other")
	require.NoError(t, err)
	require.Len(t, route, 1)
	require.Equal(t, "other", route[0].ID)
	require.Len(t, slots[0], 1)
	require.Equal(t, "paused", slots[0][0].Upstream.ID)
	_, _, err = cm.CurrentChannelForModel("chat", "example")
	require.Error(t, err)
	for _, model := range []string{"free", "free/sample"} {
		channel, index, err := cm.CurrentChannelForModel("chat", model)
		require.NoError(t, err)
		require.Equal(t, 1, index)
		require.Equal(t, FreeChannelPoolID, channel.PoolID)
		_, _, err = cm.SelectSchedulablePools("chat", model, DefaultChannelPoolID)
		require.Error(t, err)
	}
	for _, id := range []string{FreeChannelPoolID, "missing"} {
		_, _, err := cm.SelectSchedulablePools("chat", "example", id)
		require.Error(t, err)
	}
}

func TestChannelUpdate_RejectChangesBeforeReordering(t *testing.T) {
	cfg := Config{ChatUpstream: []UpstreamConfig{{UpstreamScheduling: UpstreamScheduling{Priority: 1}}}}
	set, err := cfg.channelSetFor("chat")
	require.NoError(t, err)
	for _, data := range []string{`{"priority":0}`, `{"visionCapable":true,"visionLayerEnabled":true}`} {
		var patch UpstreamUpdate
		require.NoError(t, json.Unmarshal([]byte(data), &patch))
		_, err := applyCommonUpdatesToList(set, 0, patch)
		require.Error(t, err)
		require.Equal(t, 1, cfg.ChatUpstream[0].Priority)
		require.False(t, cfg.ChatUpstream[0].VisionLayerEnabled)
	}
}

func TestChannelLifecycle_DeprecatedCleanupForgetsConnection(t *testing.T) {
	now := time.Now()
	before := UpstreamConfig{
		UpstreamIdentity:   UpstreamIdentity{ID: "old", Name: "old", APIKeys: []string{"key"}, PoolID: "custom"},
		UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusDeprecated, DeprecatedAt: new(now.Add(-deprecatedChannelTTL - time.Hour)), Priority: 2},
	}
	after, changed := applyChannelLifecycle(before, now, true)
	require.True(t, changed)
	require.Empty(t, after.APIKeys)
	require.Empty(t, after.PoolID)
	encoded, err := json.Marshal(after)
	require.NoError(t, err)
	require.JSONEq(t, `{"id":"old","name":"old","status":"deleted","priority":2}`, string(encoded))
}

func TestChannelParams_MutationsCannotReuseStaleValues(t *testing.T) {
	var channel UpstreamConfig
	channel.ExtraParams = map[string]string{" z ": ` false `, "options.seed": ` 7 `}
	changed, err := normalizeChannelParams("chat", &channel)
	require.NoError(t, err)
	require.True(t, changed)
	prepared, err := channel.ConversionOptions().ResolveExtraParams()
	require.NoError(t, err)
	require.Equal(t, "options.seed", prepared[0].Key)
	require.Equal(t, json.Number("7"), prepared[0].Value)
	require.Equal(t, false, prepared[1].Value)
	copy := channel.Clone()
	copy.ExtraParams["options.seed"] = `"7"`
	params, err := copy.ConversionOptions().ResolveExtraParams()
	require.NoError(t, err)
	require.Equal(t, "7", params[0].Value)
	copy.ExtraParams["options.seed"] = `[`
	_, err = copy.ConversionOptions().ResolveExtraParams()
	require.Error(t, err)
	for _, invalid := range []map[string]string{{" a ": "1", "a": "2"}, {"a": "1", "a-1": "1", "a.b.c": "2"}, {"model": "other"}} {
		copy.ExtraParams = invalid
		_, err := normalizeChannelParams("messages", copy)
		require.Error(t, err)
	}
	var images UpstreamConfig
	images.ImagesExtraParams = map[string]string{" output_format ": "png", "seed": "7"}
	_, err = normalizeChannelParams("images", &images)
	require.NoError(t, err)
	first, err := images.ImagesRequestParams()
	require.NoError(t, err)
	first["output_format"] = "webp"
	second, err := images.ImagesRequestParams()
	require.NoError(t, err)
	require.Equal(t, "png", second["output_format"])
	images.ImagesExtraParams["seed"] = "8"
	third, err := images.ImagesRequestParams()
	require.NoError(t, err)
	require.Equal(t, json.Number("8"), third["seed"])
	images.ImagesExtraParams["seed"] = "["
	_, err = images.ImagesRequestParams()
	require.True(t, IsConfigError(err))
}

func BenchmarkChannelParams_Prepared(b *testing.B) {
	var channel UpstreamConfig
	channel.ExtraParams = map[string]string{"options.seed": "7", "metadata": `{"key":[1,2,3]}`}
	if _, err := normalizeChannelParams("chat", &channel); err != nil {
		b.Fatal(err)
	}
	options := channel.ConversionOptions()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := options.ResolveExtraParams(); err != nil {
			b.Fatal(err)
		}
	}
}
