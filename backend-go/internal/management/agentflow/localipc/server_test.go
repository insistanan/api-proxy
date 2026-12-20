package localipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestExchange(t *testing.T) {
	const data = `{"binding":{"client":"opencode","sessionId":"ses_sample","workspace":"/sample"},"request":{"version":1,"action":"connect","body":{}}}`
	var wire bytes.Buffer
	if err := binary.Write(&wire, binary.BigEndian, uint32(len(data))); err != nil {
		t.Fatal(err)
	}
	wire.WriteString(data)
	calls := 0
	err := exchange(t.Context(), &wire, func(_ context.Context, binding Binding, raw []byte) (agentflow.LocalReceipt, error) {
		calls++
		if binding.Client != "opencode" || binding.SessionID != "ses_sample" || !bytes.Contains(raw, []byte(`"connect"`)) {
			t.Fatal("本机请求归属或正文丢失")
		}
		return agentflow.LocalReceipt{Version: agentflow.LocalProtocol, Status: "registered", RunID: "run", Turn: "turn"}, nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("请求执行次数 %d，%v", calls, err)
	}
	var n uint32
	if err := binary.Read(&wire, binary.BigEndian, &n); err != nil || int(n) != wire.Len() {
		t.Fatalf("响应帧长度错误，%v", err)
	}
	var out response
	if err := json.Unmarshal(wire.Bytes(), &out); err != nil || out.Receipt == nil || out.Receipt.Turn != "turn" {
		t.Fatalf("响应回执无效，%v", err)
	}
}

func TestBadFrameNeverCallsHandler(t *testing.T) {
	for _, size := range []uint32{0, 10, maxFrame + 1} {
		var wire bytes.Buffer
		if err := binary.Write(&wire, binary.BigEndian, size); err != nil {
			t.Fatal(err)
		}
		if err := exchange(t.Context(), &wire, func(context.Context, Binding, []byte) (agentflow.LocalReceipt, error) {
			t.Fatal("错误帧进入业务处理器")
			return agentflow.LocalReceipt{}, nil
		}); err == nil {
			t.Fatal("接受了无效长度或截断帧")
		}
	}
}

// 模拟监听器提供一条未写完请求的连接，检查停机不会一直等待对端。
type blockedListener struct {
	conn     io.ReadWriteCloser
	accepted chan struct{}
	closed   chan struct{}
}

func (l *blockedListener) accept(ctx context.Context) (io.ReadWriteCloser, error) {
	if l.conn != nil {
		conn := l.conn
		l.conn = nil
		close(l.accepted)
		return conn, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (l *blockedListener) close() error {
	close(l.closed)
	return nil
}

func TestStopDrainsBlockedConnection(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	l := &blockedListener{conn: server, accepted: make(chan struct{}), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, nil) }()
	<-l.accepted
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("停机未取消本机连接")
	}
	select {
	case <-l.closed:
		t.Fatal("处理连接时提前释放了网关监听权")
	default:
	}
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("对端未收到关闭通知，%v", err)
	}
}
