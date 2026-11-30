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
	at         time.Time
	totalAlloc uint64
	gcCount    uint32
}

// 直接输出到终端，不写入日志队列；低频采样不触发 GC，也不遍历历史正文。
func (a *app) logMemoryStats(previous *memoryLogSample) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	now := time.Now()
	cache := a.sessionManager.CacheStatus()
	const mib = 1 << 20
	fmt.Printf("%s [Memory-Stats] Go堆=%.1f MiB | Go保留=%.1f MiB | 堆空闲未归还=%.1f MiB | Responses缓存≈%.1f MiB（%d会话/%d活动轮次）| 在途历史≈%.1f MiB | goroutine=%d | GC=%d\n",
		now.Format("2006/01/02 15:04:05"),
		float64(stats.HeapAlloc)/mib, float64(stats.Sys-stats.HeapReleased)/mib,
		float64(stats.HeapIdle-stats.HeapReleased)/mib, float64(cache.HistoryBytes)/mib,
		cache.Sessions, cache.ActiveTurns, float64(cache.ActiveSnapshotBytes)/mib, runtime.NumGoroutine(), stats.NumGC)
	var allocationRate float64
	var gcDelta uint32
	if !previous.at.IsZero() {
		allocationRate = float64(stats.TotalAlloc-previous.totalAlloc) / now.Sub(previous.at).Seconds() / mib
		gcDelta = stats.NumGC - previous.gcCount
	}
	*previous = memoryLogSample{at: now, totalAlloc: stats.TotalAlloc, gcCount: stats.NumGC}
	samples := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(samples)
	queueText := "未启用"
	if store := logger.Default(); store != nil {
		queue := store.QueueSnapshot()
		queueText = fmt.Sprintf("%d条/%.1f MiB", queue.PendingEntries, float64(queue.PendingBytes)/mib)
	}
	fmt.Printf("%s [Memory-Load] 分配=%.1f MiB/s | 本周期GC=%d | GC后存活=%.1f MiB | 栈=%.1f MiB | 日志待写=%s\n",
		now.Format("2006/01/02 15:04:05"), allocationRate, gcDelta,
		float64(samples[0].Value.Uint64())/mib, float64(stats.StackInuse)/mib, queueText)
	var requests strings.Builder
	for _, status := range proxycore.ProxyRequestMemoryStatus() {
		if status.Requests == 0 {
			continue
		}
		if requests.Len() > 0 {
			requests.WriteString(" | ")
		}
		fmt.Fprintf(&requests, "%s=%d请求/%.1f MiB（最大入站=%.1f MiB）", status.Protocol,
			status.ActiveRequests, float64(status.ActiveBodyBytes)/mib, float64(status.LargestBodyBytes)/mib)
	}
	if requests.Len() > 0 {
		fmt.Printf("%s [Memory-Requests] %s\n", now.Format("2006/01/02 15:04:05"), requests.String())
	}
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
		<-listenResult
		return errors.Join(fmt.Errorf("服务器优雅关闭失败: %w", err), closeErr)
	}
	if err := <-listenResult; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("服务器监听失败: %w", err)
	}
	log.Println("[Server-Shutdown] 服务器已安全关闭")
	return nil
}
