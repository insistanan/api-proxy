package clients

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	claudeMaxContext  = "CLAUDE_CODE_MAX_CONTEXT_TOKENS"
	claudeAutoWindow  = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"
	claudeCompactPct  = "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"
	claudeDefaultPct  = "85"
	claudeDisable1M   = "CLAUDE_CODE_DISABLE_1M_CONTEXT"
	claudeSubagent    = "CLAUDE_CODE_SUBAGENT_MODEL"
	claudeTraffic     = "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"
	claudeMarket      = "CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL"
	claudeTitle       = "CLAUDE_CODE_DISABLE_TERMINAL_TITLE"
	claudeAttribution = "CLAUDE_CODE_ATTRIBUTION_HEADER"
)

// ClaudeCodeRuntime 中未提交的字段保留原值，隐私和压缩默认值仅在保存运行设置时补齐。
type ClaudeCodeRuntime struct {
	Model                  *string `json:"model"`
	EffortLevel            *string `json:"effortLevel"`
	SubagentModel          *string `json:"subagentModel"`
	MaxContextTokens       *string `json:"maxContextTokens"`
	AutoCompactWindow      *string `json:"autoCompactWindow"`
	AutoCompactPercent     *string `json:"autoCompactPercent"`
	Disable1M              *bool   `json:"disable1M"`
	DisableTraffic         *bool   `json:"disableTraffic"`
	DisableTelemetry       *bool   `json:"disableTelemetry"`
	DisableErrors          *bool   `json:"disableErrors"`
	DisableFeedback        *bool   `json:"disableFeedback"`
	DisableSurvey          *bool   `json:"disableSurvey"`
	DisableMarketplace     *bool   `json:"disableMarketplace"`
	DisableTitle           *bool   `json:"disableTitle"`
	DisableSuggestions     *bool   `json:"disableSuggestions"`
	DisableAttribution     *bool   `json:"disableAttribution"`
	PrivacyDefaultsPending bool    `json:"privacyDefaultsPending,omitempty"`
	CompactDefaultPending  bool    `json:"compactDefaultPending,omitempty"`
	NativeCompactWindow    bool    `json:"nativeCompactWindow,omitempty"`
}

func claudeValue[T any](v T) *T { return &v }

// 总开关会停用自动更新，不纳入默认值。每项同时定义禁用和明确恢复时的原生值。
type claudePrivacyOption struct {
	key               string
	field             **bool
	disabled, enabled string
}

func (r *ClaudeCodeRuntime) privacyOptions() []claudePrivacyOption {
	return []claudePrivacyOption{
		// 这两个变量只要非空就禁用，不能用 "0" 或 "false" 恢复。
		{"DISABLE_TELEMETRY", &r.DisableTelemetry, "1", ""},
		{"DISABLE_ERROR_REPORTING", &r.DisableErrors, "1", ""},
		{"DISABLE_FEEDBACK_COMMAND", &r.DisableFeedback, "1", "0"},
		{"CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY", &r.DisableSurvey, "1", "0"},
		{claudeMarket, &r.DisableMarketplace, "1", "0"},
		{claudeTitle, &r.DisableTitle, "1", "0"},
		{claudeAttribution, &r.DisableAttribution, "0", "1"},
	}
}

func hasNativeClaudeWindow(root map[string]any) bool {
	if _, ok := root["autoCompactWindow"]; ok {
		return true
	}
	for _, model := range objectValue(root["modelSettings"]) {
		if _, ok := objectValue(model)["autoCompactWindow"]; ok {
			return true
		}
	}
	return false
}

func claudeRuntime(root, env map[string]any) ClaudeCodeRuntime {
	traffic, _ := env[claudeTraffic].(string)
	suggestions, exists := root["promptSuggestionEnabled"]
	r := ClaudeCodeRuntime{
		Model:                  claudeValue(codec.StringValue(root["model"])),
		EffortLevel:            claudeValue(codec.StringValue(root["effortLevel"])),
		SubagentModel:          claudeValue(codec.StringValue(env[claudeSubagent])),
		MaxContextTokens:       claudeValue(codec.StringValue(env[claudeMaxContext])),
		AutoCompactWindow:      claudeValue(codec.StringValue(env[claudeAutoWindow])),
		AutoCompactPercent:     claudeValue(codec.StringValue(env[claudeCompactPct])),
		NativeCompactWindow:    hasNativeClaudeWindow(root),
		Disable1M:              claudeValue(claudeCodeEnvTruthy(env[claudeDisable1M])),
		DisableTraffic:         claudeValue(traffic != ""),
		DisableSuggestions:     claudeValue(!exists || suggestions == false),
		PrivacyDefaultsPending: !exists,
	}
	if _, set := env[claudeCompactPct]; !set && *r.AutoCompactWindow == "" && !r.NativeCompactWindow {
		r.AutoCompactPercent = claudeValue(claudeDefaultPct)
		r.CompactDefaultPending = true
	}
	for _, option := range r.privacyOptions() {
		value, ok := env[option.key]
		disabled := true
		switch {
		case !ok:
			r.PrivacyDefaultsPending = true
		case option.enabled == "":
			disabled = value != ""
		case option.key == claudeAttribution:
			disabled = value == "0"
		default:
			disabled = claudeCodeEnvTruthy(value)
		}
		*option.field = claudeValue(disabled)
	}
	return r
}

func (r ClaudeCodeRuntime) merge(root, env map[string]any) error {
	if r.EffortLevel != nil {
		switch *r.EffortLevel {
		case "", "low", "medium", "high", "xhigh", "max":
			setOptionalString(root, "effortLevel", *r.EffortLevel)
		default:
			return errors.New("推理强度无效")
		}
	}
	if r.Model != nil {
		setOptionalString(root, "model", strings.TrimSpace(*r.Model))
	}
	if r.DisableSuggestions != nil {
		root["promptSuggestionEnabled"] = !*r.DisableSuggestions
	} else if _, exists := root["promptSuggestionEnabled"]; !exists {
		root["promptSuggestionEnabled"] = false
	}
	for key, value := range map[string]*string{
		claudeSubagent: r.SubagentModel, claudeMaxContext: r.MaxContextTokens, claudeAutoWindow: r.AutoCompactWindow,
	} {
		if value != nil {
			setOptionalString(env, key, *value)
		}
	}
	// 用原生比例跟随实际窗口，不把一次计算出的 Token 数写回固定窗口。
	if r.AutoCompactPercent != nil {
		pct := strings.TrimSpace(*r.AutoCompactPercent)
		if pct != "" {
			n, err := strconv.ParseUint(pct, 10, 8)
			if err != nil || n < 1 || n > 100 {
				return errors.New("自动压缩比例必须是 1 到 100 的整数")
			}
			if r.AutoCompactWindow != nil && strings.TrimSpace(*r.AutoCompactWindow) != "" {
				return errors.New("切换为比例压缩时请移除固定窗口")
			}
			delete(env, claudeAutoWindow)
		}
		// 空值明确跟随客户端，缺失才使用网关默认比例。
		env[claudeCompactPct] = pct
	} else if _, set := env[claudeCompactPct]; !set && codec.StringValue(env[claudeAutoWindow]) == "" && !hasNativeClaudeWindow(root) {
		env[claudeCompactPct] = claudeDefaultPct
	}
	for key, disabled := range map[string]*bool{claudeDisable1M: r.Disable1M, claudeTraffic: r.DisableTraffic} {
		if disabled == nil {
			continue
		}
		if *disabled {
			env[key] = "1"
		} else {
			delete(env, key)
		}
	}
	// 空增量也要补全首次保存的隐私设置。显式恢复时保留键，避免下次读取又套用默认值。
	for _, option := range r.privacyOptions() {
		choice := *option.field
		if _, exists := env[option.key]; exists && choice == nil {
			continue
		}
		if choice != nil && !*choice {
			env[option.key] = option.enabled
		} else {
			env[option.key] = option.disabled
		}
	}
	return nil
}

// 校验合并后的窗口，包括旧客户端没有提交的模型族。自动压缩窗口还支持 200k、1M 等简写。
func validateClaudeWindows(root, env map[string]any) error {
	maxTokens, err := claudeWindowTokens(codec.StringValue(env[claudeMaxContext]), false)
	if err != nil {
		return fmt.Errorf("模型上下文：%w", err)
	}
	compact, err := claudeWindowTokens(codec.StringValue(env[claudeAutoWindow]), true)
	if err != nil {
		return fmt.Errorf("自动压缩窗口：%w", err)
	}
	disabled := claudeCodeEnvTruthy(env[claudeDisable1M])
	if disabled && (maxTokens > 200000 || compact > 200000) {
		return errors.New("禁止 1M 时，上下文和自动压缩窗口不能超过 200000 Token")
	}
	if maxTokens > 0 && compact > maxTokens {
		return errors.New("自动压缩窗口不能超过模型上下文")
	}
	if disabled || (maxTokens > 0 && maxTokens < 1000000) {
		models := []string{codec.StringValue(root["model"]), codec.StringValue(env[claudeSubagent]), codec.StringValue(env["ANTHROPIC_MODEL"])}
		for _, family := range claudeCodeModelFamilies {
			models = append(models, codec.StringValue(env["ANTHROPIC_DEFAULT_"+family+"_MODEL"]))
		}
		for _, model := range models {
			if strings.Contains(strings.ToLower(model), claudeCode1MSuffix) {
				return errors.New("窗口设置与 1M 声明冲突，请取消模型族勾选并检查默认模型、子代理模型和 ANTHROPIC_MODEL 的 [1m] 后缀")
			}
		}
	}
	return nil
}

func claudeWindowTokens(raw string, compact bool) (int, error) {
	if raw == "" {
		return 0, nil
	}
	scale := 1
	if compact {
		switch raw[len(raw)-1] {
		case 'k', 'K':
			scale = 1000
		case 'm', 'M':
			scale = 1000000
		}
		if scale != 1 {
			raw = raw[:len(raw)-1]
		}
	}
	n, err := strconv.ParseUint(raw, 10, 31)
	if err != nil || n == 0 || n > 2147483647/uint64(scale) {
		return 0, errors.New("请填写有效的正整数 Token 数")
	}
	count := int(n) * scale
	if compact && count < 100000 {
		return 0, errors.New("不能低于 100000 Token")
	}
	return count, nil
}
