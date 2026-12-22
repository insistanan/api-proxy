package pipeline

import (
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

type safetySnapshotReader interface {
	ContentSafetyRevision() uint64
	GetContentSafetySnapshot() (config.ContentSafetyConfig, uint64)
}

type snapshotAccessor[T any] struct {
	revision func(*T) uint64
	settings func(*T) config.ContentSafetyConfig
}

// 修订号为 0 时配置没有版本标识，只能逐字段比较。
func cachedSnapshot[T any](
	requestSettings *config.ContentSafetyConfig,
	requestRevision uint64,
	cfgManager safetySnapshotReader,
	cache *atomic.Pointer[T],
	mu *sync.Mutex,
	access snapshotAccessor[T],
	build func(config.ContentSafetyConfig, uint64) (*T, error),
) (*T, error) {
	if requestSettings == nil {
		if rev := cfgManager.ContentSafetyRevision(); rev > 0 {
			if cur := cache.Load(); cur != nil && access.revision(cur) == rev {
				return cur, nil
			}
		}
	} else if requestRevision > 0 {
		if cur := cache.Load(); cur != nil && access.revision(cur) == requestRevision {
			return cur, nil
		}
	}
	var (
		settings config.ContentSafetyConfig
		rev      uint64
	)
	if requestSettings != nil {
		settings, rev = *requestSettings, requestRevision
	} else {
		settings, rev = cfgManager.GetContentSafetySnapshot()
	}
	if !settings.Enabled {
		disabled, err := build(settings, rev)
		if err != nil {
			return nil, err
		}
		if rev > 0 {
			storeSnapshot(cache, mu, access, rev, disabled)
		}
		return disabled, nil
	}
	current := cache.Load()
	if current != nil && matchesSnapshot(current, rev, settings, access) {
		return current, nil
	}
	mu.Lock()
	defer mu.Unlock()
	current = cache.Load()
	if current != nil && matchesSnapshot(current, rev, settings, access) {
		return current, nil
	}
	next, err := build(settings, rev)
	if err != nil {
		return nil, err
	}
	if current == nil || rev == 0 || rev >= access.revision(current) {
		cache.Store(next)
	}
	return next, nil
}

func matchesSnapshot[T any](current *T, rev uint64, settings config.ContentSafetyConfig, access snapshotAccessor[T]) bool {
	if rev > 0 {
		return access.revision(current) == rev
	}
	return reflect.DeepEqual(access.settings(current), settings)
}

func storeSnapshot[T any](cache *atomic.Pointer[T], mu *sync.Mutex, access snapshotAccessor[T], rev uint64, next *T) {
	if rev == 0 {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if cur := cache.Load(); cur != nil && access.revision(cur) >= rev {
		return
	}
	cache.Store(next)
}

func buildContentSafetySnapshot(settings config.ContentSafetyConfig, rev uint64) (*contentSafetySnapshot, error) {
	if !settings.Enabled {
		return &contentSafetySnapshot{revision: rev, settings: settings}, nil
	}
	words, err := sensitive.NewWordFilter(settings.SensitiveWord)
	if err != nil {
		return nil, fmt.Errorf("初始化敏感词检测器失败: %w", err)
	}
	info, err := sensitive.NewInfoDetector(settings.SensitiveInfo)
	if err != nil {
		return nil, fmt.Errorf("初始化敏感信息检测器失败: %w", err)
	}
	credential, err := sensitive.NewCredentialDetector(settings.Credential)
	if err != nil {
		return nil, fmt.Errorf("初始化凭据检测器失败: %w", err)
	}
	custom, err := sensitive.NewCustomDetector(settings.CustomRules)
	if err != nil {
		return nil, fmt.Errorf("初始化自定义规则检测器失败: %w", err)
	}
	return &contentSafetySnapshot{revision: rev, settings: settings, allow: buildAllowlistIndex(settings), words: words, info: info, credential: credential, custom: custom}, nil
}

func buildResponseSafetySnapshot(settings config.ContentSafetyConfig, rev uint64) (*responseSafetySnapshot, error) {
	if !settings.Enabled {
		return &responseSafetySnapshot{revision: rev, settings: settings}, nil
	}
	detector, err := sensitive.NewCmdDetector(settings.DangerousCmd)
	if err != nil {
		return nil, fmt.Errorf("初始化危险命令检测器失败: %w", err)
	}
	credential, err := sensitive.NewCredentialDetector(settings.Credential)
	if err != nil {
		return nil, fmt.Errorf("初始化响应凭据检测器失败: %w", err)
	}
	return &responseSafetySnapshot{revision: rev, settings: settings, allow: buildAllowlistIndex(settings), detector: detector, credential: credential}, nil
}
