package providers

import "sync/atomic"

// StreamInputTotalReporter 由会把含缓存输入改写成 uncached 口径的流式 provider 实现：
// 客户端事件里只剩未缓存余量，换算前上游报告的输入总量经此单独交给日志、指标与账本。
// 上游未报告时返回 0。
type StreamInputTotalReporter interface {
	StreamInputTotal() int
}

// streamInputTotal 由转换 goroutine 写入、流处理层读取；客户端断连时读取会早于流结束，所以用原子值。
type streamInputTotal struct{ value atomic.Int64 }

func (t *streamInputTotal) StreamInputTotal() int { return int(t.value.Load()) }

func (t *streamInputTotal) store(total int) { t.value.Store(int64(total)) }
