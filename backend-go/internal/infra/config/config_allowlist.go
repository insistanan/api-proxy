package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

var errAllowlistNoChange = errors.New("allowlist unchanged")

// ErrAllowlistEnableConfirm 表示列表已关闭，尚未确认是否启用。
var ErrAllowlistEnableConfirm = errors.New("放行列表当前关闭，请选择只保存条目或同时启用列表")

const (
	MaxAllowlistEntryRunes = 256
	MaxAllowlistTotalItems = 1000
)

// ValidateAllowlistItem 统一校验单条放行规则的合法性（单条添加与整表保存共用）。
// mode 为 AllowlistModeExact 时按字面量语义校验：条目中的 '*' 视为普通字符，
// 因此历史遗留的纯 '*' 条目也只是匹配字面星号，不会扩大放行范围；
// mode 为 AllowlistModeWildcard 时必须包含 '*'，且拒绝仅由 '*' 组成的模式，
// 避免一键放行任意文本。
func ValidateAllowlistItem(entry string, mode AllowlistRuleMode) error {
	if strings.TrimSpace(entry) == "" {
		return proxyConfigErrorf("放行条目不能为空或纯空白")
	}
	if utf8.RuneCountInString(entry) > MaxAllowlistEntryRunes {
		return proxyConfigErrorf("单条放行条目不能超过 %d 个字符", MaxAllowlistEntryRunes)
	}
	switch mode {
	case AllowlistModeExact:
		return nil
	case AllowlistModeWildcard:
		if !strings.ContainsRune(entry, '*') {
			return proxyConfigErrorf("通配模式必须包含 '*' 通配符")
		}
		if strings.Trim(entry, "*") == "" {
			return proxyConfigErrorf("通配模式不能仅包含通配符 '*'")
		}
		return nil
	default:
		return proxyConfigErrorf("不支持的放行模式 %q", mode)
	}
}

// AddContentSafetyAllowlistEntry 按默认精确字面量模式幂等加入放行列表，并在列表关闭时启用它。
// 新调用方需要区分确认状态或通配模式时，请使用 AddContentSafetyAllowlistEntryWithOptions。
func (cm *ConfigManager) AddContentSafetyAllowlistEntry(entry string) (bool, error) {
	result, err := cm.AddContentSafetyAllowlistEntryWithOptions(entry, AllowlistAddOptions{
		Mode:            AllowlistModeExact,
		EnableAllowlist: true,
	})
	return result.Added, err
}

// AddContentSafetyAllowlistEntryWithOptions 按指定模式（exact/wildcard）将单条规则幂等加入放行列表。
// 始终返回结构化结果，区分新增、已存在、是否重新启用了放行列表（以及连带启用的旧条目数）和内容安全总开关状态。
// 当规则已存在且无需改变开关状态时，不触发磁盘或 SQLite 写入。
func (cm *ConfigManager) AddContentSafetyAllowlistEntryWithOptions(entry string, opts AllowlistAddOptions) (AllowlistAddResult, error) {
	mode := opts.Mode
	if mode == "" {
		mode = AllowlistModeExact
	}
	if err := ValidateAllowlistItem(entry, mode); err != nil {
		return AllowlistAddResult{Mode: mode}, err
	}
	result := AllowlistAddResult{Mode: mode}
	err := cm.mutateConfig(func(candidate *Config) error {
		safety := &candidate.Settings.ContentSafety
		allow := &safety.Allowlist
		// 弹窗打开期间，另一页可能修改规则或开启列表。“只保存”也不能意外放行。
		wasEnabled := allow.Enabled
		previousTotal := len(allow.Entries) + len(allow.Patterns)
		needEnable := opts.EnableAllowlist && !wasEnabled
		needConfirmation := needEnable && opts.RequireConfirmation
		if expected := opts.ExpectedContentSafetyRevision; expected != "" || needConfirmation {
			revision, err := ContentSafetyFingerprint(*safety)
			if err != nil {
				return err
			}
			if expected != "" && expected != revision {
				return fmt.Errorf("内容安全设置已变化，请重新核对后再加入放行列表: %w", ErrConfigConflict)
			}
			if needConfirmation {
				result.ReenabledEntryCount = previousTotal
				result.ConfirmationRevision = revision
				return ErrAllowlistEnableConfirm
			}
		}

		var exists bool
		if mode == AllowlistModeWildcard {
			exists = slices.Contains(allow.Patterns, entry)
		} else {
			exists = slices.Contains(allow.Entries, entry)
		}
		result.AlreadyExists = exists
		result.ContentSafetyDisabled = !safety.Enabled
		result.AllowlistEnabled = wasEnabled || needEnable
		if needEnable {
			result.ReenabledAllowlist = true
			result.ReenabledEntryCount = previousTotal
		}
		if exists && !needEnable {
			result.EntryCount = len(allow.Entries)
			result.PatternCount = len(allow.Patterns)
			return errAllowlistNoChange
		}
		if needEnable {
			allow.Enabled = true
		}
		if !exists {
			if mode == AllowlistModeWildcard {
				allow.Patterns = append(allow.Patterns, entry)
			} else {
				allow.Entries = append(allow.Entries, entry)
			}
			result.Added = true
		}
		result.EntryCount = len(allow.Entries)
		result.PatternCount = len(allow.Patterns)
		// 列表关闭时仅保存草稿，不做整表校验；开启时校验全部条目。
		return validateAllowlistConfig(*allow)
	})
	if errors.Is(err, errAllowlistNoChange) {
		return result, nil
	}
	return result, err
}

// validateAllowlistConfig 校验内容安全启用时的放行列表设置。
func validateAllowlistConfig(allowlist AllowlistConfig) error {
	if !allowlist.Enabled {
		return nil
	}
	return validateAllowlistList(allowlist)
}

// validateAllowlistList 统一校验精确条目与通配模式列表：按位置定位错误，避免原文/重复值泄漏到报错文本。
func validateAllowlistList(allowlist AllowlistConfig) error {
	total := len(allowlist.Entries) + len(allowlist.Patterns)
	if total > MaxAllowlistTotalItems {
		return proxyConfigErrorf("放行列表最多 %d 条（精确值与通配模式合计），当前 %d 条", MaxAllowlistTotalItems, total)
	}
	if err := validateAllowlistSlice(allowlist.Entries, AllowlistModeExact, "精确放行值"); err != nil {
		return err
	}
	return validateAllowlistSlice(allowlist.Patterns, AllowlistModeWildcard, "通配模式")
}

func validateAllowlistSlice(items []string, mode AllowlistRuleMode, label string) error {
	seen := make(map[string]struct{}, len(items))
	for i, item := range items {
		if err := ValidateAllowlistItem(item, mode); err != nil {
			return fmt.Errorf("第 %d 条%s无效：%w", i+1, label, err)
		}
		if _, exists := seen[item]; exists {
			return proxyConfigErrorf("第 %d 条%s与先前条目重复", i+1, label)
		}
		seen[item] = struct{}{}
	}
	return nil
}
