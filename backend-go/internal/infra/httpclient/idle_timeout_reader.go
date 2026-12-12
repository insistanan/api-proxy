package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ErrStreamIdleTimeout 流式响应空闲超时错误。
// 当上游"TCP 通但流中长时间无数据"时由 idleTimeoutReader 返回，用于检测流中挂起。
var ErrStreamIdleTimeout = errors.New("stream idle timeout: upstream sent no data for the idle timeout period")

// ErrStreamRead 标记来自上游 Body.Read 的错误，包括不实现 net.Error 的 HTTP/2 流重置。
var ErrStreamRead = errors.New("上游连接读取失败")

type streamReadError struct{ cause error }

func (e streamReadError) Error() string        { return e.cause.Error() }
func (e streamReadError) Unwrap() error        { return e.cause }
func (e streamReadError) Is(target error) bool { return target == ErrStreamRead }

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

// 流式正文按最后一次非注释数据计时，协议层可在读取阻塞期间调整期限。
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
		closed:         make(chan struct{}),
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
	closed         chan struct{}
	closeOnce      sync.Once
	closeErr       error
	// 单读者持有计时器和终态错误，Close 可以并发打断读取。
	terminal error
	request  chan int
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

// 每条流只有一个读取任务。只有收到下次请求才复用私有缓冲，既不预读，
// 也不会在超时后向调用方已复用的切片写入迟到数据。
func (r *idleTimeoutReader) readLoop() {
	var buf []byte
	for {
		select {
		case <-r.closed:
			return
		case size := <-r.request:
			if cap(buf) < size {
				buf = make([]byte, size)
			}
			n, err := r.inner.Read(buf[:size])
			select {
			case r.done <- readResult{buf: buf[:n], err: err}:
			case <-r.closed:
				return
			}
			if err != nil {
				return
			}
		}
	}
}

func (r *idleTimeoutReader) currentTimeout() (time.Duration, bool) {
	if r.control != nil && r.control.content.Load() {
		return r.contentTimeout, true
	}
	return r.idleTimeout, false
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	if r.terminal != nil {
		return 0, r.terminal
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.request == nil {
		r.request = make(chan int)
		r.done = make(chan readResult)
		go r.readLoop()
	}
	select {
	case <-r.closed:
		return 0, io.ErrClosedPipe
	case r.request <- len(p):
	}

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
		case <-r.closed:
			return 0, io.ErrClosedPipe
		case res := <-r.done:
			n := copy(p, res.buf)
			now := time.Now()
			previous := r.lastData
			if n > 0 {
				r.received += int64(n)
				r.lastData = now
				// 只有实质进展才重置空闲期限；SSE 注释保活不续命。
				if r.isProgress(res.buf) {
					r.lastProgress = now
				}
			}
			if res.err != nil && !errors.Is(res.err, io.EOF) {
				// socket 超时与本 reader 主动取消是两种故障；保留原始错误链。
				timeout, _ := r.currentTimeout()
				gap := now.Sub(previous).Truncate(time.Millisecond)
				var detail string
				switch {
				case n > 0:
					detail = fmt.Sprintf("本次读取返回 %d 字节并同时报错", n)
				case gap == 0 && r.received == 0:
					detail = "尚未收到响应正文"
				case gap == 0:
					detail = "距上次读取数据不足 1 毫秒"
				default:
					detail = fmt.Sprintf("连续 %s 未收到数据", gap)
				}
				res.err = streamReadError{fmt.Errorf("%s（已接收 %d 字节，%s，空闲上限 %s）: %w",
					ErrStreamRead, r.received, detail, timeout, res.err)}
			}
			r.terminal = res.err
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
			phase := "流式响应"
			if content {
				phase = "正文输出"
			}
			log.Printf("[%s-Stream-IdleTimeout] %s空闲超时，已接收 %d 字节，距上次实质进展 %s，空闲上限 %s，已中止流",
				r.apiType, phase, r.received, time.Since(r.lastProgress).Round(time.Millisecond), timeout)
			r.terminal = ErrStreamIdleTimeout
			if err := r.Close(); err != nil {
				r.terminal = errors.Join(r.terminal, err)
			}
			return 0, r.terminal
		}
	}
}

func (r *idleTimeoutReader) Close() error {
	r.closeOnce.Do(func() {
		close(r.closed)
		r.closeErr = r.inner.Close()
	})
	return r.closeErr
}
