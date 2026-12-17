package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// SetAllowlistStore 由装配层在启动同步前注入 SQLite 放行存储。
func (cm *ConfigManager) SetAllowlistStore(store AllowlistStore) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.allowlistStore = store
}

// SyncAllowlistEntries 启动时合并配置文件里的旧条目，保留数据库已有顺序。
func (cm *ConfigManager) SyncAllowlistEntries() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.allowlistStore == nil || cm.allowlistReady {
		return nil
	}
	// 文件可能已经替换，但进程还没来得及清理 SQLite 恢复记录。
	cm.allowlistRecoveryPending = true
	candidate := cloneConfig(cm.config)
	stored, migrate, err := cm.mergeAllowlistLocked(&candidate)
	if err != nil {
		return err
	}
	cm.allowlistReady = true
	if !migrate {
		cm.publishConfigLocked(candidate)
		return nil
	}
	err = cm.saveConfigRevisionLocked(candidate, cm.persistedDigest, &stored)
	if err != nil && !IsCommittedError(err) {
		cm.allowlistReady = false
	}
	return err
}

// 启动时内存只有旧文件的条目，须保留合并前的数据库快照供提交失败时恢复。
func (cm *ConfigManager) mergeAllowlistLocked(candidate *Config) (AllowlistEntrySnapshot, bool, error) {
	if err := cm.resolveAllowlistLocked(); err != nil {
		return AllowlistEntrySnapshot{}, false, err
	}
	stored, err := cm.allowlistStore.LoadAllowlist()
	if err != nil {
		return AllowlistEntrySnapshot{}, false, fmt.Errorf("读取 SQLite 放行列表失败: %w", err)
	}
	safety := &candidate.Settings.ContentSafety
	allow := &safety.Allowlist
	migrate := len(allow.Entries) > 0 || len(allow.Patterns) > 0
	allow.Entries = mergeAllowlistUnique(stored.Entries, allow.Entries)
	allow.Patterns = mergeAllowlistUnique(stored.Patterns, allow.Patterns)
	if safety.Enabled {
		if err := validateAllowlistConfig(*allow); err != nil {
			return AllowlistEntrySnapshot{}, false, fmt.Errorf("合并后的放行列表无效: %w", err)
		}
	}
	return stored, migrate, nil
}

func clearAllowlistEntriesForDisk(cfg *Config) {
	cfg.Settings.ContentSafety.Allowlist.Entries = nil
	cfg.Settings.ContentSafety.Allowlist.Patterns = nil
}

// 配置升级可能早于 SQLite 装配。只剥离旧文件的放行条目，保留待迁移字段与其他原始值。
func stripBackupAllowlist(data []byte, path ...string) ([]byte, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, false, err
	}
	changed := false
	for name, value := range fields {
		if len(path) == 0 {
			if (strings.EqualFold(name, "entries") || strings.EqualFold(name, "patterns")) && !isNullJSON(value) {
				delete(fields, name)
				changed = true
			}
			continue
		}
		if !strings.EqualFold(name, path[0]) {
			continue
		}
		child, stripped, err := stripBackupAllowlist(value, path[1:]...)
		if err != nil {
			return nil, false, err
		}
		if stripped {
			fields[name] = child
			changed = true
		}
	}
	if !changed {
		return data, false, nil
	}
	encoded, err := json.Marshal(fields)
	return encoded, true, err
}

func (s AllowlistEntrySnapshot) matches(allow AllowlistConfig) bool {
	return slices.Equal(s.Entries, allow.Entries) && slices.Equal(s.Patterns, allow.Patterns)
}

// 清空的是值副本中的切片头，不修改任何已发布条目。
func onlyAllowlistChanged(before, after Config) (bool, error) {
	clearAllowlistEntriesForDisk(&before)
	clearAllowlistEntriesForDisk(&after)
	beforeJSON, err := json.Marshal(before)
	if err != nil {
		return false, err
	}
	afterJSON, err := json.Marshal(after)
	if err != nil {
		return false, err
	}
	return bytes.Equal(beforeJSON, afterJSON), nil
}

func (cm *ConfigManager) replaceAllowlistLocked(allow AllowlistConfig) error {
	if err := cm.allowlistStore.ReplaceAllowlist(allow.Entries, allow.Patterns); err != nil {
		return fmt.Errorf("同步放行列表到 SQLite 失败: %w", err)
	}
	return nil
}

// 以已发布的文件版本为准。收尾失败时保留待恢复状态，阻止后续保存覆盖恢复记录。
func (cm *ConfigManager) resolveAllowlistLocked() error {
	if !cm.allowlistRecoveryPending {
		return nil
	}
	if err := cm.allowlistStore.ResolveAllowlist(cm.config.AllowlistCommitID); err != nil {
		return fmt.Errorf("恢复 SQLite 放行列表失败: %w", err)
	}
	cm.allowlistRecoveryPending = false
	return nil
}

func mergeAllowlistUnique(primary, extra []string) []string {
	merged := make([]string, 0, len(primary)+len(extra))
	seen := make(map[string]struct{}, len(primary)+len(extra))
	for _, group := range [][]string{primary, extra} {
		for _, item := range group {
			if item == "" {
				continue
			}
			if _, exists := seen[item]; exists {
				continue
			}
			seen[item] = struct{}{}
			merged = append(merged, item)
		}
	}
	return merged
}
