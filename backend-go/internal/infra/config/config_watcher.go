package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

// reloadDebounce 合并外部保存产生的多个文件事件；有上限，不会无限推迟。
const reloadDebounce = 100 * time.Millisecond

type ConfigReloadStatus struct {
	Revision    string    `json:"revision"`
	LastAttempt time.Time `json:"lastAttempt"`
	LastSuccess time.Time `json:"lastSuccess"`
	Error       string    `json:"error,omitempty"`
}

func (cm *ConfigManager) GetReloadStatus() ConfigReloadStatus {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	status := cm.reloadStatus
	status.Revision = combinedConfigDigest(cm.persistedDigest, cm.splitPersistedDigest)
	return status
}

// reloadFromDisk 热重载（watcher 触发）：在临时候选中解码与校验，
// 成功才发布；任何失败保留最后一次有效快照并记录明确错误。
// 运行期间目标文件短暂缺失或内容不完整时同样保留有效快照；
// 后续有效文件出现时自然恢复（事件会再次触发重载）。
func (cm *ConfigManager) reloadFromDisk() (reloadErr error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.reloadStatus.LastAttempt = time.Now().UTC()
	defer func() {
		if reloadErr != nil {
			cm.reloadStatus.Error = reloadErr.Error()
		} else {
			cm.reloadStatus.Error = ""
			cm.reloadStatus.LastSuccess = cm.reloadStatus.LastAttempt
		}
	}()
	data, err := os.ReadFile(cm.configFile)
	if os.IsNotExist(err) {
		log.Printf("[Config-Watcher] 警告: 配置文件暂时缺失，保留当前有效快照: %v", err)
		return fmt.Errorf("配置文件暂时缺失，保留当前有效快照: %w", err)
	}
	if err != nil {
		return err
	}
	splitFiles, splitDigests, err := cm.readSplitFilesFromDisk(true)
	if err != nil {
		log.Printf("[Config-Watcher] 警告: %v", err)
		return err
	}
	published, err := cm.applyConfigWithSplitLocked(data, splitFiles, splitDigests)
	if err != nil {
		return err
	}
	// 每分钟 resync 会重复读到同一份配置；摘要未变时 applyConfigWithSplitLocked
	// 不会发布新快照，此时不能再报"配置已重载"，否则日志被空重载淹没。
	if published {
		log.Printf("[Config-Watcher] 配置已重载")
	}
	return nil
}

// watcherTargetPath 目标配置文件的规范化绝对路径（事件过滤基准）。
func (cm *ConfigManager) watcherTargetPath() string {
	abs, err := filepath.Abs(cm.configFile)
	if err != nil {
		return filepath.Clean(cm.configFile)
	}
	return filepath.Clean(abs)
}

func (cm *ConfigManager) watcherSettingsDirPath() string {
	return filepath.Join(filepath.Dir(cm.watcherTargetPath()), settingsSubdirName)
}

func sameWatcherPath(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// ensureSettingsDirWatched 若 .config/settings 目录存在且 watcher 运行中，确保其加入监听。
func (cm *ConfigManager) ensureSettingsDirWatched() {
	cm.watcherMu.Lock()
	defer cm.watcherMu.Unlock()
	if cm.watcher == nil {
		return
	}
	dir := cm.watcherSettingsDirPath()
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	if err := cm.watcher.Add(dir); err != nil {
		log.Printf("[Config-Watcher] 警告: 监听拆分配置目录失败: %v", err)
	}
}

// isRelevantWatcherEvent 判断事件是否指向主配置文件、拆分配置目录或拆分配置文件：
// 按规范化后的路径比较（Windows 大小写不敏感），忽略临时文件与备份。
// 原子替换会以 Create + Rename 组合出现，外部编辑器以 Write/Create 出现，
// 短暂删除以 Remove 出现（后续文件恢复时 Create 再触发）。
func (cm *ConfigManager) isRelevantWatcherEvent(eventPath string) bool {
	abs, err := filepath.Abs(eventPath)
	if err != nil {
		abs = eventPath
	}
	abs = filepath.Clean(abs)
	if sameWatcherPath(abs, cm.watcherTargetPath()) {
		return true
	}
	settingsDir := cm.watcherSettingsDirPath()
	if sameWatcherPath(abs, settingsDir) {
		cm.ensureSettingsDirWatched()
		return true
	}
	for _, name := range splitFileNames {
		if sameWatcherPath(abs, filepath.Join(settingsDir, name)) {
			return true
		}
	}
	return false
}

// startWatcher 监听配置所在目录及 settings 子目录（而非目标文件本身——原子替换会改变文件
// 对象，监听文件的句柄会失效），按目标路径过滤事件，合并短时间事件后重载。
func (cm *ConfigManager) startWatcher() error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	cm.watcherMu.Lock()
	cm.watcher = watcher
	cm.watcherMu.Unlock()

	if err := watcher.Add(filepath.Dir(cm.watcherTargetPath())); err != nil {
		cm.watcherMu.Lock()
		_ = watcher.Close()
		cm.watcher = nil
		cm.watcherMu.Unlock()
		return err
	}
	cm.ensureSettingsDirWatched()

	cm.workers.Add(1)
	go cm.watchLoop(watcher.Events, watcher.Errors)
	return nil
}

// watchLoop 是 watcher 事件主循环：事件合并（防抖）后重载目标文件。
func (cm *ConfigManager) watchLoop(events <-chan fsnotify.Event, watcherErrors <-chan error) {
	defer cm.workers.Done()
	var debounce *time.Timer
	var debounceC <-chan time.Time
	resync := time.NewTicker(time.Minute)
	defer resync.Stop()
	reload := func() {
		if err := cm.reloadFromDisk(); err != nil {
			log.Printf("[Config-Watcher] 警告: 配置重载失败: %v", err)
		}
	}
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()

	for {
		select {
		case <-cm.stopChan:
			return
		case <-debounceC:
			debounceC = nil
			// 防抖重载归 watcher 自己执行，Close 能等待它完成，不遗留 AfterFunc 回调。
			log.Printf("[Config-Watcher] 检测到配置文件变化，重载配置...")
			reload()
		case <-resync.C:
			reload()
		case event, ok := <-events:
			if !ok {
				events = nil
				reload()
				continue
			}
			// 只关心目标文件的变化（Write/Create/Rename/Remove）。
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			if !cm.isRelevantWatcherEvent(event.Name) {
				continue
			}
			// 首个事件启动固定合并窗口，持续写入不会无限推迟重载。
			if debounceC != nil {
				continue
			}
			if debounce == nil {
				debounce = time.NewTimer(reloadDebounce)
			} else {
				debounce.Reset(reloadDebounce)
			}
			debounceC = debounce.C
		case err, ok := <-watcherErrors:
			if !ok {
				watcherErrors = nil
				continue
			}
			log.Printf("[Config-Watcher] 警告: 文件监听错误: %v", err)
			reload()
		}
	}
}

// Close 关闭 ConfigManager 并释放资源（幂等，可安全多次调用）。
// watcher 与生命周期工作先于下游资源退出。
func (cm *ConfigManager) Close() error {
	cm.closeOnce.Do(func() {
		// 通知所有 goroutine 停止
		if cm.stopChan != nil {
			close(cm.stopChan)
		}

		// 关闭文件监听器
		cm.watcherMu.Lock()
		if cm.watcher != nil {
			cm.closeErr = cm.watcher.Close()
			cm.watcher = nil
		}
		cm.watcherMu.Unlock()
		cm.workers.Wait()
	})
	return cm.closeErr
}
