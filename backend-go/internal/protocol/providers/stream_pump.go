package providers

import (
	"context"
	"io"

	"insistanan/api-proxy/internal/protocol/codec"
)

type streamPump struct {
	ctx       context.Context
	eventChan chan string
	errChan   chan error
}

// startStream owns the channels and binds the upstream body to client cancellation.
func startStream(ctx context.Context, body io.ReadCloser, run func(*streamPump, *codec.SSEEventReader)) (<-chan string, <-chan error, error) {
	p := &streamPump{ctx: ctx, eventChan: make(chan string, 16), errChan: make(chan error, 1)}
	go func() {
		defer close(p.eventChan)
		defer close(p.errChan)
		defer codec.BindStreamBody(ctx, body)()
		reader := codec.NewSSEEventReader(ctx, body)
		defer reader.Release()
		run(p, reader)
	}()
	return p.eventChan, p.errChan, nil
}

type streamStep uint8

const (
	streamNext   streamStep = iota
	streamFinish            // wind down the protocol, checking the reason the read stopped
	streamDone              // already delivered the terminal event, or aborted
)

func (p *streamPump) read(scanner *codec.SSEEventReader, step func(codec.SSEEvent, string) streamStep) bool {
	for scanner.Scan() {
		line, err := scanner.DataLine()
		if err != nil {
			p.fail(err)
			return false
		}
		switch step(scanner.Event(), line) {
		case streamDone:
			return false
		case streamFinish:
			return true
		}
	}
	return true
}

func (p *streamPump) sendAll(events []string) bool {
	for _, event := range events {
		if !p.send(event) {
			return false
		}
	}
	return true
}

// send 向 eventChan 发送一个事件；客户端断连（ctx 取消）时返回 false，调用方应立即退出。
func (p *streamPump) send(event string) bool {
	if p.ctx.Err() != nil {
		return false
	}
	select {
	case p.eventChan <- event:
		return true
	case <-p.ctx.Done():
		return false
	}
}

// fail 向 errChan 发送错误；客户端断连时不阻塞。
func (p *streamPump) fail(err error) {
	select {
	case p.errChan <- err:
	case <-p.ctx.Done():
	}
}

// finishRead 验证协议完成状态；取消不伪造成功，也不记录上游故障。
func (p *streamPump) finishRead(completed bool, readErr error) bool {
	if err := codec.CheckStreamCompletion(p.ctx, completed, readErr); err != nil {
		if p.ctx.Err() == nil {
			p.fail(err)
		}
		return false
	}
	return true
}
