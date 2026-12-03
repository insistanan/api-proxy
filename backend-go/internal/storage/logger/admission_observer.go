package logger

import (
	"fmt"
	"log"

	"insistanan/api-proxy/internal/infra/httpclient"
)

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
