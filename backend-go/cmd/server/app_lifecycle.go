// app_lifecycle.go 管理启动摘要、HTTP 排空与分阶段停机。
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/storage/logger"
)

// logStartupInfo 输出紧凑的启动摘要：地址与构建信息一次展示。
func (a *app) logStartupInfo() {
	setConsoleTitle("API Proxy " + Version)
	build := BuildTime
	if GitCommit != "unknown" {
		build += " · " + GitCommit
	}
	if build != "unknown" {
		fmt.Printf("\nAPI Proxy %s · %s · %s\n", Version, a.envCfg.Env, build)
	} else {
		fmt.Printf("\nAPI Proxy %s · %s\n", Version, a.envCfg.Env)
	}
	fmt.Printf("  管理台  http://localhost:%d\n", a.envCfg.Port)
	fmt.Printf("  API     http://localhost:%d/v1\n", a.envCfg.Port)
	fmt.Printf("  健康    http://localhost:%d/health\n", a.envCfg.Port)
	fmt.Printf("  内存    http://localhost:%d/api/diagnostics/memory（需管理密钥）\n", a.envCfg.Port)
	// 检查是否使用默认密码，给予提示
	if a.envCfg.ProxyAccessKey == "your-proxy-access-key" {
		fmt.Printf("  警告    访问密钥仍是默认值，建议在 .env 中修改\n")
	}
	fmt.Println()
}

type memoryLogSample struct {
	at                time.Time
	totalAlloc        uint64
	heapAlloc         uint64
	retained          uint64
	live              uint64
	gcCount           uint32
	gcCPUSeconds      float64
	gcPauseNS         uint64
	proxyRequests     [5]uint64
	adminRequests     uint64
	dashboardRequests uint64
	preparations      uint64
	heartbeats        uint64
}

func (a *app) countAdminRequest(c *gin.Context) {
	if strings.HasSuffix(c.FullPath(), "/channels/dashboard") {
		a.dashboardRequests.Add(1)
	} else {
		a.adminRequests.Add(1)
	}
	c.Next()
}

const memoryMiB = 1 << 20

// memoryMeter 用真实容量作刻度；没有分母时单独注明，不暗示进程内存有固定上限。
func memoryMeter(used, limit uint64) string {
	if limit == 0 {
		return fmt.Sprintf("%.1f MiB（无预算）", float64(used)/memoryMiB)
	}
	const width = 12
	ratio := float64(used) / float64(limit)
	filled := int(min(1, ratio)*width + 0.5)
	return fmt.Sprintf("[%s%s] %5.1f / %.1f MiB  %5.1f%%",
		strings.Repeat("█", filled), strings.Repeat("░", width-filled),
		float64(used)/memoryMiB, float64(limit)/memoryMiB, ratio*100)
}

func memoryDelta(current, previous uint64) string {
	delta := (float64(current) - float64(previous)) / memoryMiB
	if delta > -0.05 && delta < 0.05 {
		return "持平"
	}
	return fmt.Sprintf("%+.1f MiB", delta)
}

// 直接输出到终端，不写入日志队列；低频采样不触发 GC，也不遍历历史正文。
func (a *app) logMemoryStats(previous *memoryLogSample) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	now := time.Now()
	stamp := now.Format("2006/01/02 15:04:05")
	cache := a.sessionManager.CacheStatus()
	samples := []metrics.Sample{{Name: "/gc/heap/live:bytes"}, {Name: "/cpu/classes/gc/total:cpu-seconds"}}
	metrics.Read(samples)
	current := memoryLogSample{
		at: now, totalAlloc: stats.TotalAlloc, gcCount: stats.NumGC,
		heapAlloc: stats.HeapAlloc, retained: stats.Sys - stats.HeapReleased, live: samples[0].Value.Uint64(),
		gcCPUSeconds: samples[1].Value.Float64(), gcPauseNS: stats.PauseTotalNs,
		adminRequests: a.adminRequests.Load(), dashboardRequests: a.dashboardRequests.Load(),
	}
	current.preparations, current.heartbeats = a.cacheKeepalive.WorkCounts()
	var panel strings.Builder
	const divider = "────────────────────────────────────────────────────────────────────────────"
	fmt.Fprintf(&panel, "%s\n%s [Memory-Stats] 内存快照\n", divider, stamp)
	fmt.Fprintf(&panel, "  Go 堆 / Go 保留   %s\n", memoryMeter(current.heapAlloc, current.retained))
	fmt.Fprintf(&panel, "  Responses 历史    %s\n", memoryMeter(uint64(cache.HistoryBytes), uint64(cache.HistoryLimit)))
	fmt.Fprintf(&panel, "  会话 %d  ·  活动轮次 %d  ·  在途历史 ≈%.1f MiB  ·  响应 ID %d\n",
		cache.Sessions, cache.ActiveTurns, float64(cache.ActiveSnapshotBytes)/memoryMiB, cache.ResponseIDs)
	var allocationRate, gcCPU, gcPauseMS float64
	var gcDelta uint32
	if !previous.at.IsZero() {
		allocationRate = float64(current.totalAlloc-previous.totalAlloc) / now.Sub(previous.at).Seconds() / memoryMiB
		gcDelta = current.gcCount - previous.gcCount
		gcCPU = current.gcCPUSeconds - previous.gcCPUSeconds
		gcPauseMS = float64(current.gcPauseNS-previous.gcPauseNS) / float64(time.Millisecond)
		fmt.Fprintf(&panel, "  较上次   堆 %s  ·  Go 保留 %s  ·  GC 后存活 %s\n",
			memoryDelta(current.heapAlloc, previous.heapAlloc), memoryDelta(current.retained, previous.retained), memoryDelta(current.live, previous.live))
	} else {
		panel.WriteString("  首次采样 · 作为后续对比基线\n")
	}
	queueText := "未启用"
	if store := logger.Default(); store != nil {
		queue := store.QueueSnapshot()
		queueText = fmt.Sprintf("%d 条 / %.1f MiB", queue.PendingEntries, float64(queue.PendingBytes)/memoryMiB)
	}
	fmt.Fprintf(&panel, "  [Memory-Load] 分配 %.3f MiB/s  ·  GC %d 次（累计 %d）  ·  CPU %.3f s / 暂停 %.2f ms\n",
		allocationRate, gcDelta, current.gcCount, gcCPU, gcPauseMS)
	fmt.Fprintf(&panel, "  GC 后存活 %.1f MiB  ·  堆空闲未归还 %.1f MiB  ·  栈 %.1f MiB\n",
		float64(current.live)/memoryMiB, float64(stats.HeapIdle-stats.HeapReleased)/memoryMiB, float64(stats.StackInuse)/memoryMiB)
	fmt.Fprintf(&panel, "  goroutine %d  ·  日志待写 %s\n", runtime.NumGoroutine(), queueText)
	panel.WriteString("  [Memory-Requests] 本周期新增 / 当前在途\n")
	proxyActive := false
	for i, status := range proxycore.ProxyRequestMemoryStatus() {
		current.proxyRequests[i] = status.Requests
		started := status.Requests - previous.proxyRequests[i]
		if started == 0 && status.ActiveRequests == 0 {
			continue
		}
		proxyActive = true
		fmt.Fprintf(&panel, "    %-9s %d / %d  ·  在途正文 %.1f MiB  ·  启动以来最大 %.1f MiB\n", status.Protocol,
			started, status.ActiveRequests, float64(status.ActiveBodyBytes)/memoryMiB, float64(status.LargestBodyBytes)/memoryMiB)
	}
	admin := current.adminRequests - previous.adminRequests
	dashboard := current.dashboardRequests - previous.dashboardRequests
	preparations := current.preparations - previous.preparations
	heartbeats := current.heartbeats - previous.heartbeats
	if !proxyActive {
		panel.WriteString("    编排入口    0 / 0\n")
	}
	fmt.Fprintf(&panel, "    管理请求 %d（渠道看板 %d）  ·  保活准备 %d / 发送尝试 %d\n", admin+dashboard, dashboard, preparations, heartbeats)
	timings := a.sessionManager.TakeCommitTimings()
	if timings.Commits > 0 || timings.TerminalWrites > 0 {
		panel.WriteString("  [Memory-Responses] 历史提交与终态交付\n")
		if timings.Commits > 0 {
			ms := float64(time.Millisecond) * float64(timings.Commits)
			fmt.Fprintf(&panel, "    提交尝试 %d  ·  平均编码 %.2f / 入锁及校验 %.2f / SQLite 事务 %.2f ms\n",
				timings.Commits, float64(timings.Encoding)/ms, float64(timings.LockWait)/ms, float64(timings.SQLite)/ms)
		}
		if timings.TerminalWrites > 0 {
			fmt.Fprintf(&panel, "    成功终态 %d  ·  处理至交付 p95 ≤ %s\n", timings.TerminalWrites, timings.TerminalP95())
		}
	}
	panel.WriteString(divider + "\n")
	fmt.Print(panel.String())
	*previous = current
}

func (a *app) startMemoryDiagnostics(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	a.registerWorker("内存诊断", func() error {
		cancel()
		<-done
		return nil
	})
	var previous memoryLogSample
	a.logMemoryStats(&previous)
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.logMemoryStats(&previous)
			}
		}
	}()
}

// logInitf 输出装配细节。常规启动只保留摘要，LOG_LEVEL=debug 时才展开。
func logInitf(envCfg *config.EnvConfig, format string, args ...any) {
	if envCfg.LogLevel == "debug" {
		log.Printf(format, args...)
	}
}

// appCleanup 记录释放责任，同一阶段内按登记顺序逆序执行。
type appCleanup struct {
	name  string
	close func() error
}

func (a *app) registerCleanup(name string, closeResource func() error) {
	a.cleanups = append(a.cleanups, appCleanup{name: name, close: closeResource})
}

func (a *app) registerWorker(name string, stopWorker func() error) {
	a.workers = append(a.workers, appCleanup{name: name, close: stopWorker})
}

// shutdown 先停止全部后台生产者，再关闭存储；启动失败也遵循同一依赖约束。
// 每个资源只清理一次，一项失败不阻断其余清理。
func (a *app) shutdown() error {
	a.shutdownOnce.Do(func() {
		for _, phase := range [][]appCleanup{a.workers, a.cleanups} {
			for i := len(phase) - 1; i >= 0; i-- {
				cleanup := phase[i]
				log.Printf("[Server-Shutdown] 正在关闭%s", cleanup.name)
				if err := cleanup.close(); err != nil {
					a.shutdownErr = errors.Join(a.shutdownErr, fmt.Errorf("关闭%s失败: %w", cleanup.name, err))
				}
			}
		}
	})
	return a.shutdownErr
}

// serveUntilStopped 由调用方等待信号和监听结果；监听失败也会返回装配层释放资源。
func serveUntilStopped(ctx context.Context, srv *http.Server, shutdownTimeout time.Duration) error {
	// Shutdown 超时后 Close 只取消连接，不等待 handler；存储仍须等请求实际退出再关闭。
	handler := srv.Handler
	if handler == nil {
		handler = http.DefaultServeMux
	}
	var requestMu sync.Mutex
	var requests sync.WaitGroup
	accepting := true
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestMu.Lock()
		if !accepting {
			requestMu.Unlock()
			http.Error(w, "服务器正在关闭", http.StatusServiceUnavailable)
			return
		}
		requests.Add(1)
		requestMu.Unlock()
		defer requests.Done()
		handler.ServeHTTP(w, r)
	})
	defer func() {
		requestMu.Lock()
		accepting = false
		requestMu.Unlock()
		requests.Wait()
	}()
	listenResult := make(chan error, 1)
	go func() { listenResult <- srv.ListenAndServe() }()
	select {
	case err := <-listenResult:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("服务器监听失败: %w", err)
	case <-ctx.Done():
	}

	log.Println("[Server-Shutdown] 收到关闭信号，正在优雅关闭服务器...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// 超时后关闭连接，触发请求 context 取消；调用方仍须处理关闭错误。
		closeErr := srv.Close()
		if listenErr := <-listenResult; listenErr != nil && !errors.Is(listenErr, http.ErrServerClosed) {
			return errors.Join(fmt.Errorf("服务器优雅关闭失败: %w", err), closeErr, fmt.Errorf("服务器监听失败: %w", listenErr))
		}
		return errors.Join(fmt.Errorf("服务器优雅关闭失败: %w", err), closeErr)
	}
	if err := <-listenResult; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("服务器监听失败: %w", err)
	}
	log.Println("[Server-Shutdown] 服务器已安全关闭")
	return nil
}
