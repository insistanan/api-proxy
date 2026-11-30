package proxycore

import (
	"sync"

	"insistanan/api-proxy/internal/orchestration/scheduler"
)

// ProtocolMemoryStatus 仅统计解压后入站正文，不持有正文，也不包含解析树、转换及响应缓冲。
// LargestBodyBytes 为本次启动见过的最大请求，帮助识别采样间隙已结束的大请求。
type ProtocolMemoryStatus struct {
	Protocol         scheduler.ChannelKind `json:"protocol"`
	ActiveRequests   int                   `json:"active_requests"`
	ActiveBodyBytes  int64                 `json:"active_body_bytes"`
	LargestBodyBytes int64                 `json:"largest_body_bytes"`
	Requests         uint64                `json:"requests"`
}

var proxyRequestMemory = struct {
	sync.Mutex
	protocols [5]ProtocolMemoryStatus
}{protocols: [5]ProtocolMemoryStatus{
	{Protocol: scheduler.ChannelKindMessages},
	{Protocol: scheduler.ChannelKindResponses},
	{Protocol: scheduler.ChannelKindGemini},
	{Protocol: scheduler.ChannelKindChat},
	{Protocol: scheduler.ChannelKindImages},
}}

func trackProxyRequestMemory(kind scheduler.ChannelKind, bodyBytes int) func() {
	proxyRequestMemory.Lock()
	var status *ProtocolMemoryStatus
	for index := range proxyRequestMemory.protocols {
		if proxyRequestMemory.protocols[index].Protocol == kind {
			status = &proxyRequestMemory.protocols[index]
			break
		}
	}
	if status != nil {
		status.ActiveRequests++
		status.ActiveBodyBytes += int64(bodyBytes)
		status.LargestBodyBytes = max(status.LargestBodyBytes, int64(bodyBytes))
		status.Requests++
	}
	proxyRequestMemory.Unlock()
	return func() {
		if status != nil {
			proxyRequestMemory.Lock()
			status.ActiveRequests--
			status.ActiveBodyBytes -= int64(bodyBytes)
			proxyRequestMemory.Unlock()
		}
	}
}

// ProxyRequestMemoryStatus 不遍历正文或历史，固定返回五种编排入口的计数快照。
func ProxyRequestMemoryStatus() [5]ProtocolMemoryStatus {
	proxyRequestMemory.Lock()
	defer proxyRequestMemory.Unlock()
	return proxyRequestMemory.protocols
}
