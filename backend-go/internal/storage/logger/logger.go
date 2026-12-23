package logger

import (
	"sync/atomic"
	"time"
)

var defaultStore atomic.Pointer[Store]

// Config 配置正文与运行日志共用的 SQLite 存储。
type Config struct {
	DBPath          string
	PolicyProvider  func() StoragePolicy
	CleanupInterval func() time.Duration
}

func Default() *Store {
	return defaultStore.Load()
}

func Setup(cfg Config) (*Store, error) {
	store, err := openWithPolicy(cfg.DBPath, cfg.PolicyProvider, cfg.CleanupInterval)
	if err != nil {
		return nil, err
	}
	defaultStore.Store(store)
	return store, nil
}
