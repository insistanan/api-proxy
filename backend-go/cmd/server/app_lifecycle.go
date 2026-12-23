// app_lifecycle.go 管理启动摘要、HTTP 排空与分阶段停机。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
)

// startupMemSample 记录一个装配阶段结束时的 Go 堆快照。
// HeapAlloc 含尚未回收的垃圾，用来判断启动峰值来自 GC 堆还是某一步初始化。
type startupMemSample struct {
	stage string
	heap  uint64
	sys   uint64
	took  time.Duration
}

// initTimed 执行一个装配阶段并采样内存；阶段名用于启动诊断输出。
func (a *app) initTimed(stage string, init func() error) error {
	started := time.Now()
	err := init()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	sample := startupMemSample{stage: stage, heap: stats.HeapAlloc, sys: stats.HeapSys, took: time.Since(started)}
	a.lifecycle.startupMem = append(a.lifecycle.startupMem, sample)
	if a.infra.envCfg != nil && a.infra.envCfg.LogLevel == "debug" {
		slog.Debug("[启动-内存] 阶段采样", "stage", stage, "heap_mib", bytesToMiB(sample.heap), "heap_sys_mib", bytesToMiB(sample.sys), "duration_ms", sample.took.Milliseconds())
	}
	return err
}

// logStartupMemSummary 输出堆峰值所在阶段与收尾水位，便于定位启动内存尖峰。
func (a *app) logStartupMemSummary() {
	if len(a.lifecycle.startupMem) == 0 {
		return
	}
	peak := a.lifecycle.startupMem[0]
	for _, sample := range a.lifecycle.startupMem[1:] {
		if sample.heap > peak.heap {
			peak = sample
		}
	}
	last := a.lifecycle.startupMem[len(a.lifecycle.startupMem)-1]
	slog.Info("[启动-内存] 阶段汇总", "peak_stage", peak.stage, "peak_heap_mib", bytesToMiB(peak.heap), "heap_mib", bytesToMiB(last.heap), "heap_sys_mib", bytesToMiB(last.sys), "memory_limit", formatMemoryLimit(debug.SetMemoryLimit(-1)))
}

func bytesToMiB(value uint64) float64 {
	return float64(value) / (1 << 20)
}

func formatMemoryLimit(limit int64) string {
	if limit <= 0 || limit >= 1<<62 {
		return "off"
	}
	return fmt.Sprintf("%.0f MiB", float64(limit)/(1<<20))
}

// logStartupInfo 输出紧凑的启动摘要：地址与构建信息一次展示。
func (a *app) logStartupInfo() {
	setConsoleTitle("API Proxy " + Version)
	slog.Info("[服务-启动] 网关初始化完成", "version", Version, "build_time", BuildTime, "commit", GitCommit, "env", a.infra.envCfg.Env, "port", a.infra.envCfg.Port)
	build := BuildTime
	if GitCommit != "unknown" {
		build += " · " + GitCommit
	}
	if build != "unknown" {
		fmt.Printf("\nAPI Proxy %s · %s · %s\n", Version, a.infra.envCfg.Env, build)
	} else {
		fmt.Printf("\nAPI Proxy %s · %s\n", Version, a.infra.envCfg.Env)
	}
	fmt.Printf("  管理台  http://localhost:%d\n", a.infra.envCfg.Port)
	fmt.Printf("  API     http://localhost:%d/v1\n", a.infra.envCfg.Port)
	fmt.Printf("  健康    http://localhost:%d/health\n", a.infra.envCfg.Port)
	// 首次启动保留空凭据，由控制台引导完成配置。
	if a.infra.envCfg.AccessKey() == "" || a.infra.envCfg.LoginKey() == "" {
		fmt.Printf("  初始化  请打开管理台填写代理 API 密钥和独立的浏览器密码\n")
	}
	fmt.Printf("  端口    默认 3000，当前 %d，可在 .env 中手动修改 PORT 后重启\n", a.infra.envCfg.Port)
	fmt.Println()
}

// logInitf 输出装配细节。常规启动只保留摘要，LOG_LEVEL=debug 时才展开。
func logInitf(envCfg *config.EnvConfig, format string, args ...any) {
	if envCfg.LogLevel == "debug" {
		slog.Debug(fmt.Sprintf(format, args...))
	}
}

// appCleanup 记录释放责任，同一阶段内按登记顺序逆序执行。
type appCleanup struct {
	name  string
	close func() error
}

func (a *app) registerCleanup(name string, closeResource func() error) {
	a.lifecycle.cleanups = append(a.lifecycle.cleanups, appCleanup{name: name, close: closeResource})
}

func (a *app) registerWorker(name string, stopWorker func() error) {
	a.lifecycle.workers = append(a.lifecycle.workers, appCleanup{name: name, close: stopWorker})
}

// shutdown 先停止全部后台生产者，再关闭存储；启动失败也遵循同一依赖约束。
// 每个资源只清理一次，一项失败不阻断其余清理。
func (a *app) shutdown() error {
	a.lifecycle.shutdownOnce.Do(func() {
		for _, phase := range [][]appCleanup{a.lifecycle.workers, a.lifecycle.cleanups} {
			for i := len(phase) - 1; i >= 0; i-- {
				cleanup := phase[i]
				slog.Info("[服务-停机] 正在关闭资源", "resource", cleanup.name)
				if err := cleanup.close(); err != nil {
					a.lifecycle.shutdownErr = errors.Join(a.lifecycle.shutdownErr, fmt.Errorf("关闭%s失败: %w", cleanup.name, err))
				}
			}
		}
	})
	return a.lifecycle.shutdownErr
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

	slog.Info("[服务-停机] 收到关闭信号，正在优雅关闭服务器...")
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
	slog.Info("[服务-停机] 服务器已安全关闭")
	return nil
}
