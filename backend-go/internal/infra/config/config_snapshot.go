package config

import (
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"time"
)

// configSnapshot 发布后只读；配置和保活代次属于同一个版本。
// 写事务继续由 mu 串行化，文件与历史 Key 的收尾不会阻塞已发布快照读取。
type configSnapshot struct {
	config            Config
	admission         *upstreamcontrol.Controller
	keepaliveEnabled  bool
	keepaliveRevision uint64
	keepaliveSince    map[string]time.Time
}

func (cm *ConfigManager) publishReadSnapshotLocked() {
	cm.published.Store(&configSnapshot{
		config: cm.config, admission: cm.admission,
		keepaliveEnabled: cm.keepaliveEnabled, keepaliveRevision: cm.keepaliveRevision,
		keepaliveSince: cm.keepaliveSince,
	})
}

func (cm *ConfigManager) readSnapshot() *configSnapshot {
	if published := cm.published.Load(); published != nil {
		return published
	}
	// 零值管理器用于未启动的装配和同包夹具；正式实例在构造完成前已发布。
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return &configSnapshot{config: cloneConfig(cm.config), admission: cm.admission,
		keepaliveEnabled: cm.keepaliveEnabled, keepaliveRevision: cm.keepaliveRevision,
		keepaliveSince: cm.keepaliveSince}
}
