// Package localipc 只承载同一系统用户的编排请求，业务状态由 agentflow 提交。
package localipc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

const maxFrame = agentflow.MaxLocalRequest + 16<<10

// Binding 仅用于定位服务端要核对的原生输入，不是授权或投递证据。
type Binding struct {
	Client    string `json:"client"`
	SessionID string `json:"sessionId"`
	Workspace string `json:"workspace"`
}

type request struct {
	Binding Binding         `json:"binding"`
	Request json.RawMessage `json:"request"`
}

type response struct {
	Receipt *agentflow.LocalReceipt `json:"receipt,omitempty"`
	Error   string                  `json:"error,omitempty"`
	Code    string                  `json:"code,omitempty"`
}

type Handler func(context.Context, Binding, []byte) (agentflow.LocalReceipt, error)

type listener interface {
	accept(context.Context) (io.ReadWriteCloser, error)
	close() error
}

var errPeer = errors.New("本机编排连接的用户身份不符")

// 监听权由 Gateway 持有，必须等请求、反馈消费和调度器全部退出后再释放。
func serve(parent context.Context, l listener, handler Handler) error {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	slots := make(chan struct{}, 16)
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}
		conn, err := l.accept(ctx)
		if err != nil {
			<-slots
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, errPeer) {
				continue
			}
			return fmt.Errorf("接收本机连接失败，%w", err)
		}
		workers.Go(func() {
			defer func() { <-slots }()
			call, stop := context.WithTimeout(ctx, 30*time.Second)
			defer stop()
			abort := context.AfterFunc(call, func() { _ = conn.Close() })
			defer func() {
				if abort() {
					_ = conn.Close()
				}
			}()
			if err := exchange(call, conn, handler); err != nil && call.Err() == nil {
				log.Print("[AgentFlow] 本机请求未完整收发，请核对原请求回执")
			}
		})
	}
}

// 每条连接一问一答。四字节大端长度加 UTF-8 JSON，超限前不分配消息缓冲。
func exchange(ctx context.Context, conn io.ReadWriter, handler Handler) error {
	var size uint32
	if err := binary.Read(conn, binary.BigEndian, &size); err != nil {
		return err
	}
	if size == 0 || size > maxFrame {
		return agentflow.ErrInvalid
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(conn, data); err != nil {
		return err
	}
	result := respond(ctx, data, handler)
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err := binary.Write(conn, binary.BigEndian, uint32(len(raw))); err != nil {
		return err
	}
	n, err := conn.Write(raw)
	if n != len(raw) && err == nil {
		return io.ErrShortWrite
	}
	return err
}

func respond(ctx context.Context, raw []byte, handler Handler) response {
	var in request
	if agentflow.DecodeRequest(raw, &in) != nil || in.Binding.Client == "" || in.Binding.SessionID == "" ||
		in.Binding.Workspace == "" || len(in.Request) == 0 || len(in.Request) > agentflow.MaxLocalRequest {
		return response{Code: "invalid", Error: "本机编排请求无效，请核对技能版本和当前会话"}
	}
	receipt, err := handler(ctx, in.Binding, in.Request)
	switch {
	case err == nil:
		return response{Receipt: &receipt}
	case errors.Is(err, agentflow.ErrNotFound):
		return response{Code: "missing", Error: "尚未找到相符的运行或回执"}
	case errors.Is(err, agentflow.ErrInvalid):
		return response{Code: "invalid", Error: err.Error()}
	case errors.Is(err, agentflow.ErrConflict):
		return response{Code: "conflict", Error: err.Error()}
	default:
		return response{Code: "unknown", Error: "本次操作结果未确认，请核对原请求回执"}
	}
}
