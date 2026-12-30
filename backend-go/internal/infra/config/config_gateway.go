package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/infra/upstreamreq"
)

// GatewaySettings 将有部署差异的策略从 env 迁移到持久化设置。
// 日志路径与指标持久化不再是配置：日志库固定 logger.DefaultDBPath，指标始终持久化。
type GatewaySettings struct {
	EnableRequestLogs     bool   `json:"enableRequestLogs"`
	EnableResponseLogs    bool   `json:"enableResponseLogs"`
	LogCaptureMode        string `json:"logCaptureMode"`
	LogBodyLimitKB        int    `json:"logBodyLimitKB"`
	LogRetentionDays      int    `json:"logRetentionDays"`
	LogBudgetMB           int    `json:"logBudgetMB"`
	RequestTimeout        int    `json:"requestTimeout"`
	ResponseHeaderTimeout int    `json:"responseHeaderTimeout"`
	// HighReasoningHeaderTimeout 只延长请求写完后的等待，0 沿用普通值。
	HighReasoningHeaderTimeout int `json:"highReasoningHeaderTimeout"`
	StreamIdleTimeout          int `json:"streamIdleTimeout"`
	// StreamContentIdleTimeout 只在正文逐字输出期间生效，不得超过 StreamIdleTimeout。
	StreamContentIdleTimeout int   `json:"streamContentIdleTimeout"`
	MaxRequestBodySizeMB     int64 `json:"maxRequestBodySizeMB"`
	MetricsRetentionDays     int   `json:"metricsRetentionDays"`
	// HistoryCacheMB 是 Responses 会话历史的内存缓存预算；0 表示不缓存，历史仅落库。
	HistoryCacheMB int    `json:"historyCacheMB"`
	EnableCORS     bool   `json:"enableCORS"`
	CORSOrigin     string `json:"corsOrigin"`
}

func DefaultGatewaySettings() GatewaySettings {
	return GatewaySettings{
		EnableRequestLogs:          true,
		EnableResponseLogs:         true,
		LogCaptureMode:             "bounded",
		LogBodyLimitKB:             1024,
		LogRetentionDays:           2,
		LogBudgetMB:                0,
		RequestTimeout:             300000,
		ResponseHeaderTimeout:      120,
		HighReasoningHeaderTimeout: 600,
		StreamIdleTimeout:          300,
		StreamContentIdleTimeout:   120,
		MaxRequestBodySizeMB:       50,
		MetricsRetentionDays:       7,
		HistoryCacheMB:             16,
		EnableCORS:                 true,
		CORSOrigin:                 "*",
	}
}

func ValidateGatewaySettings(settings GatewaySettings) error {
	if settings.LogCaptureMode != "metadata" && settings.LogCaptureMode != "bounded" {
		return fmt.Errorf("日志采集档位必须为 metadata 或 bounded")
	}
	if settings.LogBodyLimitKB < 16 || settings.LogBodyLimitKB > 1024 {
		return fmt.Errorf("日志正文上限必须在 16 至 1024 KiB 之间")
	}
	if settings.LogRetentionDays < 1 || settings.LogRetentionDays > 365 {
		return fmt.Errorf("日志保留期必须在 1 至 365 天之间")
	}
	if settings.LogBudgetMB != 0 && (settings.LogBudgetMB < 64 || settings.LogBudgetMB > 1048576) {
		return fmt.Errorf("日志预算必须为 0（不限）或 64 至 1048576 MiB")
	}
	if settings.RequestTimeout <= 0 || settings.RequestTimeout > 86400000 {
		return fmt.Errorf("请求超时必须在 1 至 86400000 毫秒之间")
	}
	if settings.ResponseHeaderTimeout < 30 || settings.ResponseHeaderTimeout > 300 {
		return fmt.Errorf("首字节超时必须在 30 至 300 秒之间")
	}
	if seconds := settings.HighReasoningHeaderTimeout; seconds != 0 && (seconds < 30 || seconds > 900) {
		return fmt.Errorf("高强度推理等待响应头超时必须为 0（沿用普通值）或 30 至 900 秒")
	}
	if settings.StreamIdleTimeout < 30 || settings.StreamIdleTimeout > 3600 {
		return fmt.Errorf("流式空闲超时必须在 30 至 3600 秒之间")
	}
	if settings.StreamContentIdleTimeout < 30 || settings.StreamContentIdleTimeout > settings.StreamIdleTimeout {
		return fmt.Errorf("正文输出空闲超时必须在 30 秒至流式空闲超时（%d 秒）之间", settings.StreamIdleTimeout)
	}
	if settings.MaxRequestBodySizeMB <= 0 || settings.MaxRequestBodySizeMB > 1024 {
		return fmt.Errorf("请求体大小必须在 1 至 1024 MB 之间")
	}
	if settings.MetricsRetentionDays < 3 || settings.MetricsRetentionDays > 30 {
		return fmt.Errorf("指标保留期必须在 3 至 30 天之间")
	}
	if settings.HistoryCacheMB != 0 && (settings.HistoryCacheMB < 4 || settings.HistoryCacheMB > 1024) {
		return fmt.Errorf("Responses 历史缓存预算必须为 0（不缓存）或 4 至 1024 MiB")
	}
	if strings.TrimSpace(settings.CORSOrigin) == "" || strings.ContainsAny(settings.CORSOrigin, "\r\n\x00") {
		return fmt.Errorf("跨域来源不能为空或包含控制字符")
	}
	return nil
}

func ValidateDisguiseSettings(settings DisguiseSettings) error {
	if err := upstreamreq.ValidateDisguiseVersion(settings.ClaudeCodeVersion); err != nil {
		return fmt.Errorf("Claude Code %w", err)
	}
	if err := upstreamreq.ValidateDisguiseVersion(settings.CodexVersion); err != nil {
		return fmt.Errorf("Codex %w", err)
	}
	if err := upstreamreq.ValidateDisguiseVersion(settings.AntigravityVersion); err != nil {
		return fmt.Errorf("Antigravity %w", err)
	}
	if err := upstreamreq.ValidateDisguiseVersion(settings.OpenCodeVersion); err != nil {
		return fmt.Errorf("OpenCode %w", err)
	}
	if err := upstreamreq.ValidateIdentityPatterns(settings.IdentityPatterns); err != nil {
		return err
	}
	return nil
}

// migrateManagedSettings 在严格解码后只补缺失字段。显式 false、0 和空版本优先于环境变量。
func migrateManagedSettings(candidate *Config, rawGateway, rawDisguise json.RawMessage) (bool, error) {
	// 退役字段只在文件读取时声明，不能通过设置接口写入。
	gateway := struct {
		GatewaySettings
		LogRuntimeRetentionDays   *int    `json:"logRuntimeRetentionDays"`
		LogCallRetentionDays      *int    `json:"logCallRetentionDays"`
		LogBodyRetentionDays      *int    `json:"logBodyRetentionDays"`
		MetricsPersistenceEnabled *bool   `json:"metricsPersistenceEnabled"`
		LogDBPath                 *string `json:"logDBPath"`
	}{GatewaySettings: DefaultGatewaySettings()}
	var fields map[string]json.RawMessage
	if rawGateway != nil {
		if err := decodeStrictConfigJSON(rawGateway, &gateway); err != nil {
			return false, fmt.Errorf("网关配置格式无效: %w", err)
		}
		var err error
		fields, err = nonNullFields(rawGateway)
		if err != nil {
			return false, fmt.Errorf("网关配置格式无效: %w", err)
		}
	}
	next := gateway.GatewaySettings
	disguise := DisguiseSettings{AutoUpdateFromRegistry: true}
	if candidate.SchemaVersion == 0 {
		if err := applyLegacyGatewayEnv(&next, fields); err != nil {
			return false, err
		}
		disguise.ClaudeCodeVersion = strings.TrimSpace(os.Getenv("CLAUDE_CODE_DISGUISE_VERSION"))
		disguise.CodexVersion = strings.TrimSpace(os.Getenv("CODEX_DISGUISE_VERSION"))
	}
	if rawDisguise != nil {
		if err := decodeValueSettings(rawDisguise, &disguise); err != nil {
			return false, fmt.Errorf("伪装配置格式无效: %w", err)
		}
	}
	// 多种旧保留期取最大值，显式指定的新保留期始终优先。
	var longest *int
	for _, days := range []*int{gateway.LogRuntimeRetentionDays, gateway.LogCallRetentionDays, gateway.LogBodyRetentionDays} {
		if days != nil && (longest == nil || *days > *longest) {
			longest = days
		}
	}
	if longest != nil && !hasField(fields, "logRetentionDays") {
		next.LogRetentionDays = *longest
	}
	if !hasField(fields, "streamContentIdleTimeout") {
		next.StreamContentIdleTimeout = min(next.StreamContentIdleTimeout, next.StreamIdleTimeout)
	}
	candidate.Settings.Gateway = next
	candidate.Settings.Disguise = disguise
	return rawGateway == nil || rawDisguise == nil || longest != nil || gateway.MetricsPersistenceEnabled != nil || gateway.LogDBPath != nil, nil
}

// 是否显式指定字段与 encoding/json 的大小写匹配规则保持一致。
func hasField(fields map[string]json.RawMessage, name string) bool {
	for key := range fields {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

// 只有首次创建或导入无版本文件时读取已退役的网关环境变量。
func applyLegacyGatewayEnv(next *GatewaySettings, fields map[string]json.RawMessage) error {
	for _, item := range []struct {
		field, env string
		target     *bool
	}{
		{"enableRequestLogs", "ENABLE_REQUEST_LOGS", &next.EnableRequestLogs},
		{"enableResponseLogs", "ENABLE_RESPONSE_LOGS", &next.EnableResponseLogs},
		{"enableCORS", "ENABLE_CORS", &next.EnableCORS},
	} {
		if raw := os.Getenv(item.env); raw != "" && !hasField(fields, item.field) {
			if raw != "true" && raw != "false" {
				return fmt.Errorf("旧配置 %s 必须为 true 或 false", item.env)
			}
			*item.target = raw == "true"
		}
	}
	for _, item := range []struct {
		field, env string
		target     *int
	}{
		{"requestTimeout", "REQUEST_TIMEOUT", &next.RequestTimeout},
		{"responseHeaderTimeout", "RESPONSE_HEADER_TIMEOUT", &next.ResponseHeaderTimeout},
		{"streamIdleTimeout", "STREAM_IDLE_TIMEOUT", &next.StreamIdleTimeout},
		{"metricsRetentionDays", "METRICS_RETENTION_DAYS", &next.MetricsRetentionDays},
	} {
		if raw := os.Getenv(item.env); raw != "" && !hasField(fields, item.field) {
			value, err := strconv.Atoi(raw)
			if err != nil {
				return fmt.Errorf("旧配置 %s 必须为整数: %w", item.env, err)
			}
			*item.target = value
		}
	}
	if raw := os.Getenv("MAX_REQUEST_BODY_SIZE_MB"); raw != "" && !hasField(fields, "maxRequestBodySizeMB") {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("旧配置 MAX_REQUEST_BODY_SIZE_MB 必须为整数: %w", err)
		}
		next.MaxRequestBodySizeMB = value
	}
	if raw := os.Getenv("CORS_ORIGIN"); raw != "" && !hasField(fields, "corsOrigin") {
		next.CORSOrigin = raw
	}
	return nil
}

// Current 读取完整策略快照，不原地修改共享字段。
func (c *EnvConfig) Current() *EnvConfig {
	current := *c
	current.ProxyAccessKey, current.ProxyLoginKey = c.credentials()
	if c.settingsProvider != nil {
		current.applyGatewaySettings(c.settingsProvider())
	}
	return &current
}

// Snapshot 固定当前完整策略，不再跟随 provider；用于单次请求的局部副本。
func (c *EnvConfig) Snapshot() *EnvConfig {
	current := *c.Current()
	current.settingsProvider = nil
	return &current
}

func (c *EnvConfig) applyGatewaySettings(settings GatewaySettings) {
	c.EnableRequestLogs = settings.EnableRequestLogs
	c.EnableResponseLogs = settings.EnableResponseLogs
	c.LogCaptureMode = settings.LogCaptureMode
	c.LogBodyLimitKB = settings.LogBodyLimitKB
	c.RequestTimeout = settings.RequestTimeout
	c.ResponseHeaderTimeout = settings.ResponseHeaderTimeout
	c.HighReasoningHeaderTimeout = settings.HighReasoningHeaderTimeout
	c.StreamIdleTimeout = settings.StreamIdleTimeout
	c.StreamContentIdleTimeout = settings.StreamContentIdleTimeout
	c.MaxRequestBodySize = settings.MaxRequestBodySizeMB * 1024 * 1024
	c.MetricsRetentionDays = settings.MetricsRetentionDays
	c.EnableCORS = settings.EnableCORS
	c.CORSOrigin = settings.CORSOrigin
}

func (cm *ConfigManager) GetGatewaySettings() GatewaySettings {
	snapshot := cm.readSnapshot()
	return snapshot.config.Settings.Gateway
}

// WithSettings 仅在应用装配时绑定；手工构造的 EnvConfig 保持显式字段语义。
func (c *EnvConfig) WithSettings(cm *ConfigManager) *EnvConfig {
	current := *c
	current.settingsProvider = cm.GetGatewaySettings
	return current.Current()
}
