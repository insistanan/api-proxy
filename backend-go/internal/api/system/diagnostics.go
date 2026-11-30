package system

import (
	"bytes"
	"net/http"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/storage/logger"
)

// MemoryDiagnostics 必须注册在管理鉴权路由组，不向公共健康检查暴露诊断信息。
func MemoryDiagnostics(manager *session.SessionManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		samples := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		metrics.Read(samples)
		var queue any
		if store := logger.Default(); store != nil {
			queue = store.QueueSnapshot()
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{
			"runtime": runtime.Version(),
			"version": getVersion(),
			"go_memory": gin.H{
				"heap_alloc_bytes":         stats.HeapAlloc,
				"heap_live_after_gc_bytes": samples[0].Value.Uint64(),
				"total_alloc_bytes":        stats.TotalAlloc,
				"heap_objects":             stats.HeapObjects,
				"heap_inuse_bytes":         stats.HeapInuse,
				"heap_idle_bytes":          stats.HeapIdle,
				"heap_released_bytes":      stats.HeapReleased,
				"stack_inuse_bytes":        stats.StackInuse,
				"sys_bytes":                stats.Sys,
				"next_gc_bytes":            stats.NextGC,
				"last_gc_unix_nano":        stats.LastGC,
				"gc_count":                 stats.NumGC,
				"goroutines":               runtime.NumGoroutine(),
			},
			"responses_cache": manager.CacheStatus(),
			"proxy_requests":  proxycore.ProxyRequestMemoryStatus(),
			"log_queue":       queue,
		})
	}
}

// HeapDiagnostics 按需导出分配栈；只有显式传 gc=1 才触发一次 GC，平时不采集额外数据。
func HeapDiagnostics() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		switch c.Query("gc") {
		case "", "0":
		case "1":
			runtime.GC()
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "gc 只接受 0 或 1"})
			return
		}
		var profile bytes.Buffer
		if err := pprof.WriteHeapProfile(&profile); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "采集堆快照失败: " + err.Error()})
			return
		}
		c.Header("Content-Disposition", `attachment; filename="heap.pprof"`)
		c.Data(http.StatusOK, "application/octet-stream", profile.Bytes())
	}
}
