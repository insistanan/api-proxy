package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"insistanan/api-proxy/internal/api/system"
	"insistanan/api-proxy/internal/infra/config"
)

const (
	defaultMemoryLimitBytes = 256 << 20
	defaultGCPercent        = 50
)

var byteCountUnits = []struct {
	suffix string
	scale  uint64
}{
	{"KiB", 1 << 10},
	{"MiB", 1 << 20},
	{"GiB", 1 << 30},
	{"TiB", 1 << 40},
	{"B", 1},
}

func main() {
	loadedEnvFiles, err := config.LoadDotEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(loadedEnvFiles) == 0 {
		slog.Info("[环境-加载] 没有找到 .env 文件，使用环境变量或默认值")
	} else {
		slog.Info("[环境-加载] 已加载环境文件", "files", loadedEnvFiles)
	}

	if len(os.Args) > 1 && os.Args[1] == "logs" {
		if err := runLogsCLI(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := tuneRuntimeMemory(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// 设置系统 API 的版本信息。
	system.SetVersionInfo(Version, BuildTime, GitCommit)

	if err := runServer(); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

// tuneRuntimeMemory 显式设置 GC 软内存上限与触发频率。运行时只在启动早期
// 读取一次 GOMEMLIMIT/GOGC，早于 LoadDotEnv，因此 .env 中的值必须在这里
// 按官方语义重新应用；未配置时才使用默认值，配置非法则拒绝启动。
func tuneRuntimeMemory() error {
	memoryLimit, err := parseMemoryLimit(os.Getenv("GOMEMLIMIT"))
	if err != nil {
		return err
	}
	gcPercent, err := parseGCPercent(os.Getenv("GOGC"))
	if err != nil {
		return err
	}
	debug.SetMemoryLimit(memoryLimit)
	debug.SetGCPercent(gcPercent)
	return nil
}

func parseMemoryLimit(raw string) (int64, error) {
	switch raw {
	case "":
		return defaultMemoryLimitBytes, nil
	case "off":
		return math.MaxInt64, nil
	}
	limit, ok := parseByteCount(raw)
	if !ok {
		return 0, fmt.Errorf("GOMEMLIMIT 必须是字节数（可选 B/KiB/MiB/GiB/TiB 后缀）或 off: %q", raw)
	}
	return limit, nil
}

func parseGCPercent(raw string) (int, error) {
	switch raw {
	case "":
		return defaultGCPercent, nil
	case "off":
		return -1, nil
	}
	percent, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("GOGC 必须是整数或 off: %q", raw)
	}
	return percent, nil
}

func parseByteCount(raw string) (int64, bool) {
	scale := uint64(1)
	for _, unit := range byteCountUnits {
		if strings.HasSuffix(raw, unit.suffix) {
			scale = unit.scale
			raw = strings.TrimSuffix(raw, unit.suffix)
			break
		}
	}
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || n > math.MaxInt64/scale {
		return 0, false
	}
	return int64(n * scale), true
}

// runServer 给完整停机设置期限。到期由 main 以失败状态退出进程，
// 不在请求或生产者仍运行时抢先关闭它们依赖的数据库。
func runServer() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	result := make(chan error, 1)
	go func() { result <- runApplication(ctx) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
	}
	// 恢复信号默认行为，第二次 Ctrl+C 可以立即终止卡住的 I/O。
	stop()
	return awaitShutdown(result, 30*time.Second)
}

func awaitShutdown(result <-chan error, budget time.Duration) error {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-timer.C:
		return fmt.Errorf("完整停机超过 %s，仍有请求或资源未退出，强制结束进程；未落盘数据可能丢失", budget)
	}
}

func runApplication(ctx context.Context) (err error) {
	application, err := newApp(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, application.shutdown()) }()

	addr := application.infra.envCfg.ListenAddress()
	application.logStartupInfo()
	srv := &http.Server{
		Addr:              addr,
		Handler:           application.infra.engine,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	return serveUntilStopped(ctx, srv, 10*time.Second)
}
