package config

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoredConfig_RetiredFieldsStayAtReadBoundary(t *testing.T) {
	data := []byte(`{
		"currentUpstream":1,"currentResponsesUpstream":1,
		"claudeCodeDisguiseEnabled":true,"codexDisguiseEnabled":true,
		"clientDisguiseByProtocol":{"messages":" off ","gemini":"off"},
		"upstream":[{}, {"serviceType":"openai","clientIdentityMode":"compatibility"}],
		"responsesUpstream":[{"status":"active","serviceType":"claude","clientIdentityMode":"compatibility"},{"status":"disabled"}]
	}`)
	var cfg Config
	_, err := decodeStoredConfig(data, &cfg)
	require.NoError(t, err)
	normalizeChannelListsIn(&cfg)
	require.Equal(t, ChannelStatusDisabled, cfg.Upstream[0].Status)
	require.Equal(t, ChannelStatusActive, cfg.Upstream[1].Status)
	require.Equal(t, ChannelStatusActive, cfg.ResponsesUpstream[0].Status)
	require.Equal(t, ClientIdentityClaudeCode, cfg.Upstream[1].ClientIdentityMode)
	require.Equal(t, ClientIdentityCodex, cfg.ResponsesUpstream[0].ClientIdentityMode)
	require.Equal(t, ClientDisguiseOff, cfg.ClientDisguiseByProtocol["messages"])
	require.Equal(t, ClientDisguiseCodex, cfg.ClientDisguiseByProtocol["responses"])
	require.Equal(t, ClientDisguiseAntigravity, cfg.ClientDisguiseByProtocol["gemini"])
	require.False(t, IsClientIdentityMode("compatibility"))
	encoded, err := json.Marshal(cfg)
	require.NoError(t, err)
	for _, key := range []string{"currentUpstream", "currentResponsesUpstream", "claudeCodeDisguiseEnabled", "codexDisguiseEnabled", "compatibility"} {
		require.NotContains(t, string(encoded), `"`+key+`"`)
	}
	_, err = decodeStoredConfig([]byte(`{"schemaVersion":1,"currentUpstream":1}`), &Config{})
	require.Error(t, err)
}

func TestBranchConcurrency_DefaultOnlyWhenAbsent(t *testing.T) {
	var channel UpstreamConfig
	var update UpstreamUpdate
	var kilo KiloFreeConfig
	for _, target := range []any{&channel, &update, &kilo} {
		require.NoError(t, json.Unmarshal([]byte(`{}`), target))
		for _, value := range []string{"null", "0", "-2", "9007199254740992"} {
			require.Error(t, json.Unmarshal([]byte(`{"maxBranchConcurrency":`+value+`}`), target))
		}
	}
	require.Equal(t, DefaultBranchConcurrency, channel.MaxBranchConcurrency)
	require.Equal(t, DefaultBranchConcurrency, kilo.MaxBranchConcurrency)
	require.Nil(t, update.MaxBranchConcurrency)
	require.Nil(t, update.MaxConcurrency)
	require.NoError(t, json.Unmarshal([]byte(`{"maxConcurrency":9,"maxBranchConcurrency":4}`), &update))
	require.Equal(t, 9, *update.MaxConcurrency)
	require.Equal(t, 4, *update.MaxBranchConcurrency)
	for _, invalid := range []string{`{"maxConcurrency":null}`, `{"maxConcurrency":0}`} {
		require.Error(t, json.Unmarshal([]byte(invalid), &update))
		require.Equal(t, 9, *update.MaxConcurrency)
	}
}

func TestSplitConfig_PartialFilesDoNotInheritInlineSettings(t *testing.T) {
	data := []byte(`{"schemaVersion":1,"insights":{"review":{"autoEnabled":true}},"officialSkills":{"webResearch":{"channels":["old"],"saveSources":true}}}`)
	files := map[string][]byte{
		splitFileInsights:       []byte(`{"groupChat":{"timedSpeech":false}}`),
		splitFileOfficialSkills: []byte(`{"webResearch":{"channels":[],"saveSources":false}}`),
	}
	cfg, changed, rewrite, err := prepareCandidate(data, files, true)
	require.NoError(t, err)
	require.True(t, changed)
	require.False(t, rewrite[splitFileInsights])
	require.False(t, rewrite[splitFileOfficialSkills])
	require.False(t, cfg.Insights.Review.AutoEnabled)
	require.False(t, cfg.Insights.GroupChat.TimedSpeech)
	require.Equal(t, DefaultInsightsSettings().GroupChat.IntervalMinutes, cfg.Insights.GroupChat.IntervalMinutes)
	require.Equal(t, DefaultOfficialSkillsSettings(), cfg.OfficialSkills)
	for name, invalid := range map[string][]string{
		splitFileInsights:       {`null`, `{"review":null}`, `{"groupChat":{"intervalMinutes":0}}`, `{"review":{"unknown":false}}`, `{} {}`},
		splitFileOfficialSkills: {`null`, `{"generateImage":null}`, `{"generateImage":{"count":0}}`, `{"webResearch":{"unknown":true}}`},
	} {
		for _, raw := range invalid {
			_, _, _, err := prepareCandidate(data, map[string][]byte{name: []byte(raw)}, true)
			require.Error(t, err, "%s: %s", name, raw)
		}
	}
}

func TestChannelMigration_SwapOnlyLivePoolAssignments(t *testing.T) {
	data := []byte(`{"schemaVersion":1,"chatPools":[
		{"id":"default","name":"selected","modelMatcher":"example"},
		{"id":"old","name":"others","modelMatcher":"*"}],
		"chatUpstream":[{"id":"removed","status":"deleted"},
		{"id":"selected","baseUrl":"https://example.com","status":"disabled"},
		{"id":"others","baseUrl":"https://example.com","status":"disabled","poolId":"old"}]}`)
	cfg, changed, _, err := prepareCandidate(data, nil, false)
	require.NoError(t, err)
	require.True(t, changed)
	require.Empty(t, cfg.ChatUpstream[0].PoolID)
	require.Equal(t, "old", cfg.ChatUpstream[1].PoolID)
	require.Equal(t, DefaultChannelPoolID, cfg.ChatUpstream[2].PoolID)
	route, err := SelectChannelPoolRoute(cfg.ChatPools, "example")
	require.NoError(t, err)
	require.Equal(t, cfg.ChatUpstream[1].PoolID, route[0].ID)
	main, err := marshalCoreConfig(cfg)
	require.NoError(t, err)
	_, changed, _, err = prepareCandidate(main, nil, false)
	require.NoError(t, err)
	require.False(t, changed)
}

func TestChannelMigration_OnlyAtStorageBoundary(t *testing.T) {
	for _, option := range []string{`"compaction":{"enabled":true}`, `"httpVersion":"1.1"`} {
		channel := `{"id":"ch","baseUrl":"https://example.com","status":"disabled",` + option + `}`
		require.Error(t, json.Unmarshal([]byte(channel), &UpstreamConfig{}))
		cfg, changed, _, err := prepareCandidate([]byte(`{"schemaVersion":1,"chatUpstream":[`+channel+`]}`), nil, false)
		require.NoError(t, err)
		require.True(t, changed)
		encoded, err := marshalCoreConfig(cfg)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), `"compaction"`)
		require.NotContains(t, string(encoded), `"httpVersion"`)
		_, changed, _, err = prepareCandidate(encoded, nil, false)
		require.NoError(t, err)
		require.False(t, changed)
	}
	for _, invalid := range []string{`"unknown":true`, `"modelMapping":{"a":"b"}`} {
		_, _, _, err := prepareCandidate([]byte(`{"schemaVersion":1,"upstream":[{"compaction":{},`+invalid+`}]}`), nil, false)
		require.Error(t, err)
	}
}

func TestStoredChannels_DecodeBySchemaRegardlessOfFieldOrder(t *testing.T) {
	var cfg Config
	data := []byte(`{"ChatUpstream":[{"HTTPVERSION":null,"modelMapping":{"a":"one","b":["two"]},"visionCapable":false,"maxBranchConcurrency":7}]}`)
	changed, err := decodeStoredConfig(data, &cfg)
	require.NoError(t, err)
	require.True(t, changed)
	require.Len(t, cfg.ChatUpstream, 1)
	channel := cfg.ChatUpstream[0]
	require.Equal(t, map[string][]string{"a": {"one"}, "b": {"two"}}, channel.ModelMapping)
	require.False(t, channel.VisionCapable)
	require.Equal(t, 7, channel.MaxBranchConcurrency)
	for _, invalid := range []string{`"modelMapping":{"a":"one"}`, `"maxBranchConcurrency":null`, `"maxConcurrency":null`, `"unexpected":1`} {
		_, err := decodeStoredConfig([]byte(`{"ChatUpstream":[{"compaction":{},`+invalid+`}],"schemaVersion":1}`), &Config{})
		require.Error(t, err)
	}
}

func TestChannelVisionDefaults_PreserveOtherVisionOptions(t *testing.T) {
	var cfg Config
	_, err := decodeStoredConfig([]byte(`{"chatUpstream":[{"excludeFromConversation":true,"visionLayerModel":"selected"}]}`), &cfg)
	require.NoError(t, err)
	require.Len(t, cfg.ChatUpstream, 1)
	require.True(t, cfg.ChatUpstream[0].VisionCapable)
	require.True(t, cfg.ChatUpstream[0].ExcludeFromConversation)
	require.Equal(t, "selected", cfg.ChatUpstream[0].VisionLayerModel)
}

func TestSplitConfig_KeepExplicitSkillsAndBuiltinReferences(t *testing.T) {
	data := []byte(`{"schemaVersion":1,"freeChannels":{"kilo":{"enabled":true,"models":["example"]}},"officialSkills":{"generateImage":{"model":"old"}}}`)
	files := map[string][]byte{splitFileOfficialSkills: []byte(`{"generateImage":{"model":"selected"},"webResearch":{"saveSources":false,"channels":[]}}`)}
	cfg, mainChanged, missing, err := prepareCandidate(data, files, true)
	require.NoError(t, err)
	require.True(t, mainChanged)
	require.True(t, missing[splitFileInsights])
	require.Equal(t, "selected", cfg.OfficialSkills.GenerateImage.Model)
	require.Equal(t, 1, cfg.OfficialSkills.GenerateImage.Count)
	require.Equal(t, DefaultWebResearchSkillSettings(), cfg.OfficialSkills.WebResearch)
	main, err := marshalCoreConfig(cfg)
	require.NoError(t, err)
	files, err = marshalAllSplitFiles(cfg)
	require.NoError(t, err)
	_, mainChanged, missing, err = prepareCandidate(main, files, true)
	require.NoError(t, err)
	require.False(t, mainChanged)
	require.Empty(t, missing)
}

func TestClientIdentity_ProbeUsesEntrySnapshot(t *testing.T) {
	var cm ConfigManager
	cm.config.ClientDisguiseByProtocol = map[string]string{"messages": ClientDisguiseClaudeCode, "chat": ClientDisguiseCodex}
	cm.publishReadSnapshotLocked()
	var channel UpstreamConfig
	channel.ServiceType = "openai"
	require.Error(t, cm.BindClientIdentity(&channel, ""))
	require.Error(t, cm.BindClientIdentity(&channel, "unknown"))
	require.NoError(t, cm.BindClientIdentity(&channel, "messages"))
	probe := channel.ForBaseURL("https://example.com")
	require.Equal(t, ClientIdentityClaudeCode, probe.EffectiveClientIdentityMode())
	require.NoError(t, cm.BindClientIdentity(&channel, "chat"))
	require.Equal(t, ClientIdentityCodex, channel.EffectiveClientIdentityMode())
	channel.ClientIdentityMode = ClientIdentityOpenCode
	require.Equal(t, ClientIdentityOpenCode, channel.EffectiveClientIdentityMode())
	require.NoError(t, cm.BindClientIdentity(&channel, "images"))
	require.Equal(t, ClientIdentityAPI, channel.EffectiveClientIdentityMode())
}

func TestContentSafetyMigration_StoredOnly(t *testing.T) {
	for _, tc := range []struct {
		name, input, mode string
		enabled           bool
	}{
		{"旧规则", `{"sensitiveInfo":{"enabled":true,"enabledRules":["api_key"]}}`, "mask", true},
		{"独立开关", `{"sensitiveInfo":{"enabled":true,"enabledRules":["api_key"]},"credential":{"enabled":false}}`, "block", false},
		{"旧处置", `{"credential":{"userInputMode":"mask","enabledRules":["api_key"]}}`, "mask", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(`{"settings":{"contentSafety":` + tc.input + `}}`)
			var candidate Config
			_, err := decodeStoredConfig(data, &candidate)
			require.NoError(t, err)
			safety := candidate.Settings.ContentSafety
			require.Equal(t, tc.mode, safety.SensitiveData.Mode)
			require.Equal(t, tc.enabled, safety.Credential.Enabled)
			require.Equal(t, []string{"api_key"}, safety.Credential.EnabledRules)
			require.False(t, safety.SensitiveInfo.Enabled)
			require.Empty(t, safety.SensitiveInfo.EnabledRules)
		})
	}
}

func TestDecisionGate_OnlyStoredConfigAcceptsRetiredName(t *testing.T) {
	data := []byte(`{"schemaVersion":1,"settings":{"contentSafety":{"dangerousCmd":{"aiGate":{"protocol":"systemone"}}}}}`)
	var candidate Config
	var input SettingsPatch
	require.NoError(t, json.Unmarshal([]byte(`{"contentSafety":{"dangerousCmd":{"aiGate":{"protocol":"systemone"}}}}`), &input))
	require.Error(t, ValidateContentSafetyConfig(*input.ContentSafety))
	changed, err := decodeStoredConfig(data, &candidate)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "decisions", candidate.Settings.ContentSafety.DangerousCmd.AIGate.Protocol)
	require.NoError(t, ValidateContentSafetyConfig(candidate.Settings.ContentSafety))
}

func TestGatewayMigration_StoredValuesTakePriority(t *testing.T) {
	t.Setenv("ENABLE_REQUEST_LOGS", "invalid")
	t.Setenv("STREAM_IDLE_TIMEOUT", "65")
	t.Setenv("CLAUDE_CODE_DISGUISE_VERSION", "1.2.3")
	var candidate Config
	data := []byte(`{"settings":{"gateway":{"enableRequestLogs":false,"logBodyRetentionDays":3,"logCallRetentionDays":12,"historyCacheMB":0},"disguise":{"claudeCodeVersion":"","autoUpdateFromRegistry":false}}}`)
	_, err := decodeStoredConfig(data, &candidate)
	require.NoError(t, err)
	gateway := candidate.Settings.Gateway
	require.False(t, gateway.EnableRequestLogs)
	require.Equal(t, 12, gateway.LogRetentionDays)
	require.Equal(t, 65, gateway.StreamContentIdleTimeout)
	require.Zero(t, gateway.HistoryCacheMB)
	require.Empty(t, candidate.Settings.Disguise.ClaudeCodeVersion)
	require.False(t, candidate.Settings.Disguise.AutoUpdateFromRegistry)
	_, err = migrateManagedSettings(&Config{}, nil, nil)
	require.ErrorContains(t, err, "ENABLE_REQUEST_LOGS")
	current := Config{SchemaVersion: currentConfigSchema}
	_, err = migrateManagedSettings(&current, nil, nil)
	require.NoError(t, err)
	require.Equal(t, DefaultGatewaySettings(), current.Settings.Gateway)
	require.Empty(t, current.Settings.Disguise.ClaudeCodeVersion)
	for _, raw := range []string{`{"historyCacheMB":null}`, `null`, `{"logRetentionDays":"invalid"}`, `{"unknown":true}`} {
		_, err = migrateManagedSettings(&current, json.RawMessage(raw), nil)
		require.Error(t, err, raw)
	}
	_, err = migrateManagedSettings(&current, json.RawMessage(`{"LogRetentionDays":1,"logRuntimeRetentionDays":7}`), nil)
	require.NoError(t, err)
	require.Equal(t, 1, current.Settings.Gateway.LogRetentionDays)
	for _, raw := range []string{`null`, `{"autoUpdateFromRegistry":null}`, `{"codexVersion":null}`} {
		_, err := migrateManagedSettings(&current, nil, json.RawMessage(raw))
		require.Error(t, err, raw)
	}
}

func TestScheduleConfig_RequireProjectedFields(t *testing.T) {
	input := ScheduleConfig{ScheduleSettings: DefaultScheduleSettings(), ChatIntervalMinutes: 15, CacheKeepalives: []CacheKeepaliveSchedule{}}
	data, err := json.Marshal(input)
	require.NoError(t, err)
	var decoded ScheduleConfig
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.Equal(t, input, decoded)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &fields))
	for key, invalid := range map[string][]string{
		"chatEnabled":         {"", `null`},
		"chatTimedSpeech":     {"", `null`},
		"chatIntervalMinutes": {"", `null`},
		"chatAwaySpeech":      {"", `null`},
		"chatJitterPercent":   {"", `null`},
		"reviewAutoEnabled":   {"", `null`},
		"fingerprint":         {`{"protocols":[]}`, `{"enabled":false}`, `{"enabled":null,"protocols":[]}`},
		"cacheKeepalives":     {"", `null`, `[{"paused":false}]`, `[{"enabled":true}]`, `[{"enabled":null,"paused":false}]`, `[{"enabled":true,"paused":false,"unknown":true}]`},
		"disguiseAutoUpdate":  {`false`},
	} {
		original := fields[key]
		for _, value := range invalid {
			if value == "" {
				delete(fields, key)
			} else {
				fields[key] = json.RawMessage(value)
			}
			data, err := json.Marshal(fields)
			require.NoError(t, err)
			require.Error(t, json.Unmarshal(data, &decoded), "%s: %s", key, value)
			require.Equal(t, input, decoded)
		}
		if original == nil {
			delete(fields, key)
		} else {
			fields[key] = original
		}
	}
	input.ChatJitterPercent = 0
	input.Fingerprint.Enabled = false
	input.Fingerprint.Protocols = []string{}
	input.CacheKeepalives = []CacheKeepaliveSchedule{{Protocol: "chat", ChannelID: "sample", Enabled: false, Paused: false}}
	data, err = json.Marshal(input)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.Equal(t, input, decoded)
}

func TestScheduleDefaults_PreserveExplicitValues(t *testing.T) {
	read := func(raw string) (Config, error) {
		candidate, _, _, err := prepareCandidate([]byte(`{"schemaVersion":1,"settings":{"schedules":`+raw+`}}`), nil, false)
		return candidate, err
	}
	candidate, err := read(`{"chatJitterPercent":0,"fingerprint":{"enabled":false,"protocols":[]}}`)
	require.NoError(t, err)
	settings := candidate.Settings.Schedules
	require.Zero(t, settings.ChatJitterPercent)
	require.False(t, settings.Fingerprint.Enabled)
	require.Equal(t, []string{}, settings.Fingerprint.Protocols)
	require.Equal(t, DefaultScheduleSettings().Fingerprint.IntervalMinutes, settings.Fingerprint.IntervalMinutes)
	for _, raw := range []string{`null`, `{"fingerprint":null}`, `{"fingerprint":{"unknown":1}}`, `{"chatJitterPercent":null}`, `{"chatAwaySpeech":null}`, `{"fingerprint":{"enabled":null}}`, `{"fingerprint":{"intervalMinutes":null}}`} {
		_, err := read(raw)
		require.Error(t, err, raw)
	}
}
