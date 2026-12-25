// 日志存储入口：默认实例、运行日志写入与准入观测接入。

package logger

import (
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/infra/httpclient"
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

func init() {
	httpclient.SetAdmissionEventObserver(func(event httpclient.AdmissionEvent) {
		reqID := RequestIDFromContext(event.Ctx)
		attemptID := AttemptIDFromContext(event.Ctx)
		log.Printf("[Upstream-Admission] requestId=%s attemptId=%s 等待=%dms 上游发送次数=%d 准入结果=%v",
			reqID, attemptID, event.Waited.Milliseconds(), event.Attempts, event.Err)
		if reqID == "" {
			return
		}
		result := "已取得执行名额"
		if event.Err != nil {
			result = event.Err.Error()
		}
		RecordTraffic(TrafficLog{
			RequestID: reqID,
			AttemptID: attemptID,
			Phase:     PhaseUpstreamAdmission,
			Body:      fmt.Sprintf("本次排队 %d 毫秒，累计上游发送 %d 次。%s", event.Waited.Milliseconds(), event.Attempts, result),
		})
	})
}
