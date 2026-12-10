package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync/atomic"
	"time"
)

// ErrStreamIdleTimeout 流式响应空闲超时错误。
// 当上游"TCP 通但流中长时间无数据"时由 idleTimeoutReader 返回，用于检测流中挂起。
var ErrStreamIdleTimeout = errors.New("stream idle timeout: upstream sent no data for the idle timeout period")

// StreamIdleControl 让协议层按流阶段切换空闲超时。
// 正文逐字输出时模型不会长时间停顿，沉默超过正文超时即判定上游卡住；
// 思考阶段和内容块之间仍按基础空闲超时等待。nil 表示该响应未启用分阶段超时，方法均为空操作。
type StreamIdleControl struct {
	content atomic.Bool
	changed chan struct{}
}

type streamIdleControlKey struct{}

func newStreamIdleControl() *StreamIdleControl {
	return &StreamIdleControl{changed: make(chan struct{}, 1)}
}

// StreamIdleControlOf 取出 Send 为该流式响应登记的阶段控制。
func StreamIdleControlOf(resp *http.Response) *StreamIdleControl {
	if resp.Request == nil {
		return nil
	}
	control, _ := resp.Request.Context().Value(streamIdleControlKey{}).(*StreamIdleControl)
	return control
}

func withStreamIdleControl(ctx context.Context, control *StreamIdleControl) context.Context {
	return context.WithValue(ctx, streamIdleControlKey{}, control)
}

// EnterContent 在收到正文增量后调用，之后的读取改用正文超时。
func (c *StreamIdleControl) EnterContent() { c.set(true) }

// LeaveContent 在正文块结束后调用，恢复基础空闲超时。
func (c *StreamIdleControl) LeaveContent() { c.set(false) }

func (c *StreamIdleControl) set(content bool) {
	if c == nil || c.content.Swap(content) == content {
		return
	}
	// 读取方可能正阻塞在旧期限上，通知它按新阶段重算。
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

// newIdleTimeoutReader 包装 io.ReadCloser，在读操作时检测空闲超时。
//
// 背景：流式响应使用无整体超时的客户端（避免误杀思考模型的长静默期），
// 导致"上游挂起（TCP 通但永不发数据）"时 handler 无限等待。
// 本 reader 在每次 Read 时 select 空闲超时：底层 Read 阻塞期间若超过
// idleTimeout 无数据，则关闭底层连接解阻塞，返回 ErrStreamIdleTimeout。
//
// 设计要点：
//   - 计时基准是「最后一次实质进展」，不是本次 Read 的起点，也不是任意字节：
//     SSE 注释行（行首 ":"）是上游保活，不产出内容，不能重置计时，
//     否则上游只发 ":" 就能一直续命，直到客户端自己超时；
//   - 默认值应保守（如 5 分钟），避免思考模型 1-2 分钟无输出被误杀；
//   - 仅对流式响应启用，普通请求不走此包装；
//   - 底层数据读入按 len(p) 分配的私有缓冲再 copy 给调用方：超时返回后
//     stale goroutine 只写自己的缓冲，不会写入调用方已复用的 p（数据竞争）；
//   - 超时后 reader 进入废弃态，后续 Read 直接返回 ErrStreamIdleTimeout，
//     不再对已 Close 的底层并发起读（io.Reader 终态错误语义）。
//     缓冲、结果通道和计时器跨成功读取复用；每次仍用 goroutine 隔离阻塞读取；
//   - control 处于正文阶段时改用 contentTimeout；control 为 nil 时只按 idleTimeout 判定。
func newIdleTimeoutReader(inner io.ReadCloser, idleTimeout, contentTimeout time.Duration, control *StreamIdleControl, apiType string) io.ReadCloser {
	if idleTimeout <= 0 {
		return inner // 未配置空闲超时，直接透传
	}
	return &idleTimeoutReader{
		inner:          inner,
		idleTimeout:    idleTimeout,
		contentTimeout: contentTimeout,
		control:        control,
		apiType:        apiType,
		lastData:       time.Now(),
		lastProgress:   time.Now(),
		atLineStart:    true,
	}
}

type idleTimeoutReader struct {
	inner          io.ReadCloser
	idleTimeout    time.Duration
	contentTimeout time.Duration
	control        *StreamIdleControl
	apiType        string
	// timedOut 标记空闲超时已发生（终态）。只在 Read 的调用方 goroutine
	// 内读写（io.Reader 不约定并发调用），无需加锁。
	timedOut bool
	buffer   []byte
	done     chan readResult
	timer    *time.Timer
	// 只在 Read 调用方更新；失败时保留已收字节和静默时长，不记录正文。
	received int64
	lastData time.Time
	// lastProgress 是最后一次实质进展（非 SSE 注释行）的时间，空闲期限从这里算。
	lastProgress time.Time
	// SSE 行的位置状态，跨 Read 保留：注释行只是保活，不算进展。
	atLineStart bool
	inComment   bool
}

// isProgress 判断本次读到的字节是否包含实质进展。
// SSE 注释行（行首 ":" 到行尾）由上游用来保活，不代表在产出内容；
// 把它计入进展会让只发 ":" 的僵尸流永远不超时。其余字节都算进展。
func (r *idleTimeoutReader) isProgress(p []byte) bool {
	progress := false
	for _, b := range p {
		if b == '\n' || b == '\r' {
			r.atLineStart = true
			r.inComment = false
			continue
		}
		if r.atLineStart {
			r.inComment = b == ':'
			r.atLineStart = false
		}
		if !r.inComment {
			progress = true
		}
	}
	return progress
}

type readResult struct {
	buf []byte
	err error
}

func (r *idleTimeoutReader) currentTimeout() (time.Duration, bool) {
	if r.control != nil && r.control.content.Load() {
		return r.contentTimeout, true
	}
	return r.idleTimeout, false
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	if r.timedOut {
		return 0, ErrStreamIdleTimeout
	}

	// 私有缓冲：与调用方的 p 解耦，超时放弃读取后 stale goroutine
	// 的迟到写入只会落在私有缓冲里，随 GC 回收。
	if len(p) == 0 {
		return 0, nil
	}
	if cap(r.buffer) < len(p) {
		r.buffer = make([]byte, len(p))
	}
	buf := r.buffer[:len(p)]
	if r.done == nil {
		r.done = make(chan readResult, 1)
	}
	done := r.done
	go func() {
		n, err := r.inner.Read(buf)
		done <- readResult{buf: buf[:n], err: err}
	}()

	timeout, _ := r.currentTimeout()
	// 首次计时也按最后一次实质进展算，避免前一个 Read 的保活字节白送一整段期限。
	initial := max(0, timeout-time.Since(r.lastProgress))
	if r.timer == nil {
		r.timer = time.NewTimer(initial)
	} else {
		r.timer.Reset(initial)
	}
	defer r.timer.Stop()
	var changed <-chan struct{}
	if r.control != nil {
		changed = r.control.changed
	}

	for {
		select {
		case res := <-done:
			n := copy(p, res.buf)
			if n > 0 {
				r.received += int64(n)
				r.lastData = time.Now()
				// 只有实质进展才重置空闲期限；SSE 注释保活不续命。
				if r.isProgress(res.buf) {
					r.lastProgress = time.Now()
				}
			}
			if res.err != nil && !errors.Is(res.err, io.EOF) {
				// socket 超时与本 reader 主动取消是两种故障；保留原始错误链。
				timeout, _ := r.currentTimeout()
				return n, fmt.Errorf("上游连接读取失败（已接收 %d 字节，连续 %s 未收到数据，空闲上限 %s）: %w",
					r.received, time.Since(r.lastData).Round(time.Millisecond), timeout, res.err)
			}
			return n, res.err
		case <-changed:
			// 阶段切换后按最后一次实质进展重算期限，已超出新期限时立即判定。
			timeout, _ = r.currentTimeout()
			r.timer.Reset(max(0, timeout-time.Since(r.lastProgress)))
		case <-r.timer.C:
			timeout, content := r.currentTimeout()
			// 期限从最后一次实质进展算起：注释保活不续命，长思考的 delta 正常续命。
			if remaining := timeout - time.Since(r.lastProgress); remaining > 0 {
				// 计时器按切换前的较短期限触发，阶段已恢复宽松超时。
				r.timer.Reset(remaining)
				continue
			}
			// 空闲超时：关闭底层连接以解阻塞 pending Read，返回超时错误。
			if content {
				log.Printf("[%s-Stream-IdleTimeout] 警告: 正文输出中断（距上次实质进展已 %.0f 秒，期间仅收到保活），判定上游卡住，已中止流", r.apiType, timeout.Seconds())
			} else {
				log.Printf("[%s-Stream-IdleTimeout] 警告: 流式响应空闲超时（距上次实质进展已 %.0f 秒，期间仅收到保活），判定上游挂起，已中止流", r.apiType, timeout.Seconds())
			}
			r.timedOut = true
			_ = r.inner.Close()
			return 0, ErrStreamIdleTimeout
		}
	}
}

func (r *idleTimeoutReader) Close() error {
	return r.inner.Close()
}
