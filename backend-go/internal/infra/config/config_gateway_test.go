package config

import (
	"encoding/json"
	"testing"
)

func clearManagedEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"ENABLE_REQUEST_LOGS", "ENABLE_RESPONSE_LOGS", "REQUEST_TIMEOUT", "RESPONSE_HEADER_TIMEOUT",
		"STREAM_IDLE_TIMEOUT", "MAX_REQUEST_BODY_SIZE_MB", "METRICS_RETENTION_DAYS",
		"ENABLE_CORS", "CORS_ORIGIN",
		"CLAUDE_CODE_DISGUISE_VERSION", "CODEX_DISGUISE_VERSION",
	} {
		t.Setenv(key, "")
	}
}

func TestManagedSettingsMigration(t *testing.T) {
	clearManagedEnv(t)
	t.Setenv("ENABLE_REQUEST_LOGS", "false")
	t.Setenv("ENABLE_RESPONSE_LOGS", "false")
	t.Setenv("METRICS_RETENTION_DAYS", "30")
	t.Setenv("REQUEST_TIMEOUT", "600000")
	t.Setenv("STREAM_IDLE_TIMEOUT", "900")
	t.Setenv("CLAUDE_CODE_DISGUISE_VERSION", "7.1.1")

	for _, raw := range []string{`{}`, `{"settings":{}}`} {
		var candidate Config
		changed, err := migrateManagedSettings(&candidate, []byte(raw))
		if err != nil || !changed {
			t.Fatalf("迁移失败: changed=%v err=%v", changed, err)
		}
		gateway := candidate.Settings.Gateway
		if gateway.EnableRequestLogs || gateway.EnableResponseLogs || gateway.MetricsRetentionDays != 30 || gateway.RequestTimeout != 600000 || gateway.StreamIdleTimeout != 900 {
			t.Fatalf("旧部署策略未保留: %+v", gateway)
		}
		if candidate.Settings.Disguise.ClaudeCodeVersion != "7.1.1" || !candidate.Settings.Disguise.AutoUpdateFromRegistry {
			t.Fatal("旧版本迁移或缺失 settings 默认值错误")
		}
		// 迁移结果持久化后，旧 env 再变化也不能覆盖用户设置。
		encoded, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("CLAUDE_CODE_DISGUISE_VERSION", "8.1.1")
		t.Setenv("METRICS_RETENTION_DAYS", "3")
		var restored Config
		if err := json.Unmarshal(encoded, &restored); err != nil {
			t.Fatal(err)
		}
		changed, err = migrateManagedSettings(&restored, encoded)
		if err != nil || changed || restored.Settings.Disguise.ClaudeCodeVersion != "7.1.1" || restored.Settings.Gateway.MetricsRetentionDays != 30 {
			t.Fatalf("重复迁移改写了已保存设置: changed=%v err=%v", changed, err)
		}
		t.Setenv("CLAUDE_CODE_DISGUISE_VERSION", "7.1.1")
		t.Setenv("METRICS_RETENTION_DAYS", "30")
	}
}

func TestManagedSettingsPreserveExplicitValues(t *testing.T) {
	clearManagedEnv(t)
	t.Setenv("CLAUDE_CODE_DISGUISE_VERSION", "7.1.1")
	t.Setenv("ENABLE_REQUEST_LOGS", "true")
	data := []byte(`{"settings":{"gateway":{"enableRequestLogs":false},"disguise":{"claudeCodeVersion":"","codexVersion":"","autoUpdateFromRegistry":false}}}`)
	var candidate Config
	if err := json.Unmarshal(data, &candidate); err != nil {
		t.Fatal(err)
	}
	if _, err := migrateManagedSettings(&candidate, data); err != nil {
		t.Fatal(err)
	}
	if candidate.Settings.Gateway.EnableRequestLogs || candidate.Settings.Disguise.AutoUpdateFromRegistry || candidate.Settings.Disguise.ClaudeCodeVersion != "" {
		t.Fatal("显式 false 或空版本不得被旧 env 或默认值覆盖")
	}
}

func TestManagedSettingsRejectInvalidEnv(t *testing.T) {
	clearManagedEnv(t)
	t.Setenv("REQUEST_TIMEOUT", "invalid")
	var candidate Config
	if _, err := migrateManagedSettings(&candidate, []byte(`{}`)); err == nil {
		t.Fatal("无效旧配置必须返回错误，不能悄悄回退到默认超时")
	}
}

// 旧配置缺少正文输出空闲超时时，补的默认值不得超过已有的流式空闲超时，否则服务无法启动。
func TestStreamContentIdleTimeoutMigrationFollowsStreamIdleTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, raw, env string
		want           int
	}{
		{"配置文件流式空闲超时低于默认值", `{"settings":{"gateway":{"streamIdleTimeout":60}}}`, "", 60},
		{"旧环境变量流式空闲超时低于默认值", `{}`, "90", 90},
		{"流式空闲超时高于默认值时补默认值", `{"settings":{"gateway":{"streamIdleTimeout":600}}}`, "", 120},
		{"已有显式值保持不变", `{"settings":{"gateway":{"streamIdleTimeout":600,"streamContentIdleTimeout":300}}}`, "", 300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearManagedEnv(t)
			t.Setenv("STREAM_IDLE_TIMEOUT", tc.env)
			var candidate Config
			if err := json.Unmarshal([]byte(tc.raw), &candidate); err != nil {
				t.Fatal(err)
			}
			if _, err := migrateManagedSettings(&candidate, []byte(tc.raw)); err != nil {
				t.Fatalf("迁移失败: %v", err)
			}
			if got := candidate.Settings.Gateway.StreamContentIdleTimeout; got != tc.want {
				t.Fatalf("正文输出空闲超时 = %d，期望 %d", got, tc.want)
			}
		})
	}
}

func TestLogPolicyMigrationPreservesExistingCollection(t *testing.T) {
	clearManagedEnv(t)
	for _, enabled := range []bool{false, true} {
		raw, err := json.Marshal(map[string]any{"settings": map[string]any{"gateway": map[string]any{"enableRequestLogs": enabled, "enableResponseLogs": enabled}}})
		if err != nil {
			t.Fatal(err)
		}
		var candidate Config
		if _, err := migrateManagedSettings(&candidate, raw); err != nil {
			t.Fatal(err)
		}
		gateway := candidate.Settings.Gateway
		if gateway.EnableRequestLogs != enabled || gateway.EnableResponseLogs != enabled || gateway.LogCaptureMode != "bounded" || gateway.LogBodyLimitKB != 1024 || gateway.LogRetentionDays != 2 || gateway.LogBudgetMB != 0 || gateway.HistoryCacheMB != 16 {
			t.Fatalf("日志迁移改变原行为: %+v", gateway)
		}
	}
}

func TestRejectInvalidLogPolicy(t *testing.T) {
	for _, change := range []func(*GatewaySettings){
		func(s *GatewaySettings) { s.LogCaptureMode = "full" },
		func(s *GatewaySettings) { s.LogBodyLimitKB = 2048 },
		func(s *GatewaySettings) { s.LogRetentionDays = 0 },
		func(s *GatewaySettings) { s.LogRetentionDays = 366 },
		func(s *GatewaySettings) { s.LogBudgetMB = 1 },
		func(s *GatewaySettings) { s.HistoryCacheMB = 2 },
		func(s *GatewaySettings) { s.HistoryCacheMB = 2048 },
		func(s *GatewaySettings) { s.StreamContentIdleTimeout = 29 },
		func(s *GatewaySettings) { s.StreamIdleTimeout, s.StreamContentIdleTimeout = 60, 61 },
	} {
		settings := DefaultGatewaySettings()
		change(&settings)
		if err := ValidateGatewaySettings(settings); err == nil {
			t.Fatalf("无效日志策略未被拒绝: %+v", settings)
		}
	}
}

// 旧配置仍带已退役的日志字段时必须能启动，并把三项保留期合并为单一值。
func TestLegacyLogRetentionFieldsMigrate(t *testing.T) {
	clearManagedEnv(t)
	raw := []byte(`{"settings":{"gateway":{"logRuntimeRetentionDays":3,"logCallRetentionDays":7,"logBodyRetentionDays":1,"metricsPersistenceEnabled":true,"logDBPath":".config/logs.db"}}}`)
	var candidate Config
	retired, err := decodeStoredConfig(raw, &candidate)
	if err != nil {
		t.Fatalf("旧日志字段不应阻止配置解码: %v", err)
	}
	if !retired {
		t.Fatal("旧日志字段应标记为需要回写")
	}
	if _, err := migrateManagedSettings(&candidate, raw); err != nil {
		t.Fatalf("旧日志字段迁移失败: %v", err)
	}
	if got := candidate.Settings.Gateway.LogRetentionDays; got != 7 {
		t.Fatalf("合并保留期应取旧字段最大值 7，实际 %d", got)
	}
}
