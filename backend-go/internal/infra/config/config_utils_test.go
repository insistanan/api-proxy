package config

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContentSafetyMasterSwitch_DefaultAndSerialization(t *testing.T) {
	settings := DefaultContentSafetyConfig()
	require.False(t, settings.Enabled, "内容安全总开关应默认关闭")
	require.NoError(t, json.Unmarshal([]byte(`{"sensitiveInfo":{"enabled":true}}`), &settings))
	require.False(t, settings.Enabled, "缺少总开关字段不能根据子规则推断为开启")
	settings.Enabled = true
	body, err := json.Marshal(settings)
	require.NoError(t, err)
	var restored ContentSafetyConfig
	require.NoError(t, json.Unmarshal(body, &restored))
	require.False(t, !restored.Enabled || !restored.SensitiveInfo.Enabled, "序列化必须保留总开关及子规则的独立状态")
}

func TestValidateContentSafetyRejectsUnknownSensitiveDataMode(t *testing.T) {
	for _, mode := range []string{"", "fallback", "MASK"} {
		settings := DefaultContentSafetyConfig()
		settings.Enabled = true
		settings.SensitiveData.Mode = mode
		require.Errorf(t, ValidateContentSafetyConfig(settings), "无效敏感数据处置模式 %q 应显式报错", mode)
	}
}

func TestMigrateContentSafetyLegacyAPIKeyRule(t *testing.T) {
	t.Run("mixed rules split api key into credential group", func(t *testing.T) {
		settings := ContentSafetyConfig{
			SensitiveInfo: SensitiveInfoConfig{
				Enabled:      true,
				EnabledRules: []string{"api_key", SensitiveInfoRuleEmail},
			},
		}
		raw := []byte(`{"sensitiveWord":{"enabled":false},"sensitiveInfo":{"enabled":true,"enabledRules":["api_key","email"]},"dangerousCmd":{"enabled":false,"enabledRules":[]}}`)
		require.True(t, migrateContentSafetyConfig(&settings, raw), "旧版 API Key 规则应触发配置迁移")
		require.False(t, !settings.Credential.Enabled || settings.SensitiveData.Mode != ContentSafetyModeMask ||
			len(settings.Credential.EnabledRules) != 1 || settings.Credential.EnabledRules[0] != CredentialRuleAPIKey, "凭据迁移结果错误: %+v", settings.Credential)
		require.Falsef(t, len(settings.SensitiveInfo.EnabledRules) != 1 || settings.SensitiveInfo.EnabledRules[0] != SensitiveInfoRuleEmail, "个人信息规则迁移结果错误: %+v", settings.SensitiveInfo)
	})

	t.Run("api key only rule keeps credential group enabled", func(t *testing.T) {
		settings := ContentSafetyConfig{
			SensitiveInfo: SensitiveInfoConfig{
				Enabled:      true,
				EnabledRules: []string{"api_key"},
			},
		}
		raw := []byte(`{"sensitiveWord":{"enabled":false},"sensitiveInfo":{"enabled":true,"enabledRules":["api_key"]},"dangerousCmd":{"enabled":false,"enabledRules":[]}}`)
		require.True(t, migrateContentSafetyConfig(&settings, raw), "旧版仅 API Key 规则应触发配置迁移")
		require.False(t, settings.SensitiveInfo.Enabled || len(settings.SensitiveInfo.EnabledRules) != 0, "旧版 API Key 不应继续留在个人信息配置: %+v", settings.SensitiveInfo)
		require.False(t, !settings.Credential.Enabled || settings.SensitiveData.Mode != ContentSafetyModeMask ||
			len(settings.Credential.EnabledRules) != 1 || settings.Credential.EnabledRules[0] != CredentialRuleAPIKey, "旧版仅 API Key 规则迁移后不应被意外关闭: %+v", settings.Credential)
	})
}

func TestValidateContentSafetyRejectsEnabledGroupWithoutRules(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ContentSafetyConfig)
	}{
		{name: "敏感词", mutate: func(settings *ContentSafetyConfig) { settings.SensitiveWord.Enabled = true }},
		{name: "个人信息", mutate: func(settings *ContentSafetyConfig) { settings.SensitiveInfo.Enabled = true }},
		{name: "凭据", mutate: func(settings *ContentSafetyConfig) { settings.Credential.Enabled = true }},
		{name: "危险命令", mutate: func(settings *ContentSafetyConfig) { settings.DangerousCmd.Enabled = true }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			settings := DefaultContentSafetyConfig()
			settings.Enabled = true
			test.mutate(&settings)
			require.Error(t, ValidateContentSafetyConfig(settings), "启用但未选择规则应返回错误")
		})
	}
}

// 源键顺序按映射归一化：去空白去重、剪掉已不存在的键，缺失键按字典序追加到末尾。
func TestNormalizeModelMappingOrder(t *testing.T) {
	mapping := map[string][]string{"*": {"a"}, "codex": {"b"}, "sonnet": {"c"}}
	got := normalizeModelMappingOrder([]string{" sonnet ", "gone", "sonnet", "codex"}, mapping)
	want := []string{"sonnet", "codex", "*"}
	require.True(t, slices.Equal(got, want), "顺序归一化结果错误: got %v, want %v", got, want)
	require.False(t, normalizeModelMappingOrder(nil, mapping) != nil, "未传顺序时应返回 nil，走遗留匹配语义")
	require.False(t, normalizeModelMappingOrder([]string{"codex"}, nil) != nil, "映射为空时应返回 nil")
}

// 模型名只按原样参与精确、模糊与通配匹配，不做方括号后缀剥离。
func TestResolveUpstreamModel(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		upstream *UpstreamConfig
		want     string
	}{
		{
			name:     "bracketed name hits exact mapping key",
			model:    "opus[1m]",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"opus[1m]": {"deepseek-v4-pro"}}}},
			want:     "deepseek-v4-pro",
		},
		{
			name:     "bracketed name fuzzy-matches shorter source",
			model:    "opus[1m]",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"opus": {"deepseek-v4-pro"}}}},
			want:     "deepseek-v4-pro",
		},
		{
			name:     "bracketed name without mapping passes through unchanged",
			model:    "claude-opus-4-8[1m]",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{}}},
			want:     "claude-opus-4-8[1m]",
		},
		{
			name:     "bracketed name does not strip to reach a longer source",
			model:    "opus[1m]",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"claude-opus": {"deepseek-v4-pro"}}}},
			want:     "opus[1m]",
		},
		{
			name:     "default model wins over name matching",
			model:    "sonnet[1m]",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{DefaultModel: "gpt-5.4"}},
			want:     "gpt-5.4",
		},
		{
			name:     "plain name with nil upstream passes through",
			model:    "fable",
			upstream: nil,
			want:     "fable",
		},
		{
			name:     "wildcard mapping handles every model",
			model:    "custom-model-2026",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}}}},
			want:     "gpt-5.4",
		},
		{
			name:     "wildcard mapping takes precedence over specific mapping",
			model:    "gpt-5.4-codex",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}, "codex": {"gpt-5.4-codex"}}}},
			want:     "gpt-5.4",
		},
		{
			name:     "ordered mapping puts explicit rule above wildcard",
			model:    "gpt-5.4-codex",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}, "codex": {"gpt-5.4-codex"}}, ModelMappingOrder: []string{"codex", "*"}}},
			want:     "gpt-5.4-codex",
		},
		{
			name:     "ordered mapping wildcard first still wins",
			model:    "gpt-5.4-codex",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}, "codex": {"gpt-5.4-codex"}}, ModelMappingOrder: []string{"*", "codex"}}},
			want:     "gpt-5.4",
		},
		{
			name:     "ordered mapping wildcard applies to empty model",
			model:    "",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}}, ModelMappingOrder: []string{"*"}}},
			want:     "gpt-5.4",
		},
		{
			name:     "ordered mapping without wildcard leaves empty model unresolved",
			model:    "",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"codex": {"gpt-5.4-codex"}}, ModelMappingOrder: []string{"codex"}}},
			want:     "",
		},
		{
			name:     "ordered mapping falls back to wildcard for unknown model",
			model:    "custom-model-2026",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}, "codex": {"gpt-5.4-codex"}}, ModelMappingOrder: []string{"codex", "*"}}},
			want:     "gpt-5.4",
		},
		{
			// "*" 兜底必须排在空模型早退之前：内部自动模式依赖空模型解析出可发送模型，
			// 只配 "*" 的透传渠道不能被误判为解析不出模型。
			name:     "wildcard mapping applies to empty model",
			model:    "",
			upstream: &UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{ModelMapping: map[string][]string{"*": {"gpt-5.4"}}}},
			want:     "gpt-5.4",
		},
		{
			name:     "empty model without mapping stays empty",
			model:    "",
			upstream: &UpstreamConfig{},
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveUpstreamModel(tt.model, tt.upstream); got != tt.want {
				t.Errorf("ResolveUpstreamModel() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLegacyModelMappingOnlyMigratesUnversionedFiles(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	legacy := []byte(`{"upstream":[{"baseUrl":"https://api.example.com","apiKeys":["test-key"],"serviceType":"openai","modelMapping":{"opus":"gpt-4o","sonnet":["gpt-4o","gpt-4o-mini"]}}]}`)
	candidate, migrated, err := cm.prepareCandidate(legacy)
	require.False(t, err != nil || !migrated || candidate.SchemaVersion != currentConfigSchema, "旧文件迁移失败: migrated=%v err=%v", migrated, err)
	assertStringSlice(t, candidate.Upstream[0].ModelMapping["opus"], []string{"gpt-4o"})
	assertStringSlice(t, candidate.Upstream[0].ModelMapping["sonnet"], []string{"gpt-4o", "gpt-4o-mini"})
	current := append([]byte(`{"schemaVersion":1,`), legacy[1:]...)
	if _, _, err := cm.prepareCandidate(current); err == nil {
		t.Fatal("当前版本不能重新进入旧格式迁移")
	}
	var upstream UpstreamConfig
	require.Error(t, json.Unmarshal([]byte(`{"modelMapping":{"opus":"gpt-4o"}}`), &upstream), "新增渠道不能接受旧模型映射")
	var update UpstreamUpdate
	require.Error(t, json.Unmarshal([]byte(`{"modelMapping":{"opus":"gpt-4o"}}`), &update), "编辑渠道不能接受旧模型映射")
}

func TestApplyChannelBasicUpdates_EmptyOrderPreservesLegacyPrecedence(t *testing.T) {
	upstream := &UpstreamConfig{
		UpstreamIdentity: UpstreamIdentity{
			ID:          "ch-legacy",
			Name:        "旧渠道",
			ServiceType: "claude",
			BaseURL:     "https://api.example.com",
		},
		UpstreamModelRouting: UpstreamModelRouting{
			ModelMapping:         map[string][]string{"demo": {"A"}, "demo-pro": {"B"}},
			ModelMappingChannels: map[string]map[string]string{"demo-pro": {"B": "ch-target"}},
		},
	}

	// 保存无关字段并携带空顺序切片时，继续沿用遗留精确匹配优先级（demo-pro 命中 B 及目标渠道）。
	desc := "更新后的描述"
	_, err := applyChannelBasicUpdates(upstream, 0, UpstreamUpdate{
		UpstreamUpdateIdentity: UpstreamUpdateIdentity{Description: &desc},
		UpstreamUpdateModelRouting: UpstreamUpdateModelRouting{
			ModelMapping:         map[string][]string{"demo": {"A"}, "demo-pro": {"B"}},
			ModelMappingOrder:    []string{},
			ModelMappingChannels: map[string]map[string]string{"demo-pro": {"B": "ch-target"}},
		},
	}, "Messages")
	require.NoError(t, err)
	require.Nil(t, upstream.ModelMappingOrder)

	targets := ResolveUpstreamModelTargets("demo-pro", upstream)
	require.Equal(t, []UpstreamModelTarget{{Model: "B", ChannelID: "ch-target"}}, targets)

	// 用户显式调整顺序后，按显式顺序第一条命中生效。
	_, err = applyChannelBasicUpdates(upstream, 0, UpstreamUpdate{
		UpstreamUpdateModelRouting: UpstreamUpdateModelRouting{
			ModelMapping:         map[string][]string{"demo": {"A"}, "demo-pro": {"B"}},
			ModelMappingOrder:    []string{"demo", "demo-pro"},
			ModelMappingChannels: map[string]map[string]string{"demo-pro": {"B": "ch-target"}},
		},
	}, "Messages")
	require.NoError(t, err)
	require.Equal(t, []string{"demo", "demo-pro"}, upstream.ModelMappingOrder)

	targets = ResolveUpstreamModelTargets("demo-pro", upstream)
	require.Equal(t, []UpstreamModelTarget{{Model: "A"}}, targets)
}

func BenchmarkResolveUpstreamModelTargets(b *testing.B) {
	for _, tc := range []struct {
		name string
		up   UpstreamConfig
		want int
	}{
		{"passthrough", UpstreamConfig{}, 1},
		{"mixed", UpstreamConfig{UpstreamModelRouting: UpstreamModelRouting{
			ModelMapping:         map[string][]string{"demo": {"a", "b", "c"}},
			ModelMappingChannels: map[string]map[string]string{"demo": {"b": "other"}},
		}}, 3},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if len(ResolveUpstreamModelTargets("demo", &tc.up)) != tc.want {
					b.Fatal("模型候选数量变化")
				}
			}
		})
	}
}

func TestModelTargets_ChannelsStayWithModels(t *testing.T) {
	up := &UpstreamConfig{}
	require.Empty(t, ResolveUpstreamModelTargets("", up))
	up.ModelMapping = map[string][]string{"*": {"a", "b", "c"}}
	up.ModelMappingChannels = map[string]map[string]string{"*": {"b": "other"}}
	targets := ResolveUpstreamModelTargets("", up)
	require.Equal(t, []UpstreamModelTarget{{Model: "a"}, {Model: "b", ChannelID: "other"}, {Model: "c"}}, targets)
	targets[0].Model = "changed"
	require.Equal(t, "a", up.ModelMapping["*"][0])
	up.DefaultModel = "b"
	require.Equal(t, []UpstreamModelTarget{{Model: "b"}}, ResolveUpstreamModelTargets("demo", up))
}

func TestExplicitActivationRequestsFailureStateReset(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		reset bool
	}{
		{"active", `{"status":"active"}`, true},
		{"normalized-active", `{"status":" ACTIVE "}`, true},
		{"suspended", `{"status":"suspended"}`, false},
		{"disabled", `{"status":"disabled"}`, false},
		{"unchanged-status", `{"name":"改名"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, status := range []string{ChannelStatusActive, ChannelStatusSuspended} {
				upstream := UpstreamConfig{UpstreamIdentity: UpstreamIdentity{APIKeys: []string{"fixture-key"}}, UpstreamScheduling: UpstreamScheduling{Status: status}}
				var update UpstreamUpdate
				require.NoError(t, json.Unmarshal([]byte(tc.input), &update))
				reset, err := applyCommonUpdates(&upstream, 0, update, "test")
				require.NoError(t, err)
				require.Falsef(t, reset != tc.reset, "原状态=%s，更新=%s，重置=%v，期望=%v", status, tc.input, reset, tc.reset)
			}
		})
	}
}

func assertStringSlice(t *testing.T, got []string, want []string) {
	t.Helper()
	require.False(t, len(got) != len(want), "len(got) = %d, want %d; got=%v", len(got), len(want), got)
	for i := range want {
		require.False(t, got[i] != want[i], "got[%d] = %q, want %q; got=%v", i, got[i], want[i], got)
	}
}
