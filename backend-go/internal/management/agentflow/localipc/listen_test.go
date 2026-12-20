//go:build windows || linux || darwin

package localipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"insistanan/api-proxy/internal/management/agentflow"
)

// 每个平台都使用独立地址。即使接收循环已退出，监听权也要保留至显式关闭。
func TestLocalListenerLifecycle(t *testing.T) {
	open, dial := isolatedEndpoint(t)
	l, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if l != nil {
			if err := l.close(); err != nil {
				t.Error(err)
			}
		}
	}()
	checkExclusive := func() {
		t.Helper()
		if second, err := open(); err == nil {
			t.Fatalf("另一个监听者取得同一地址，关闭结果 %v", second.close())
		}
	}
	checkExclusive()
	// 客户端在服务端第一次 accept 之前就退出。
	early, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	if err := early.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	text := strings.Repeat("回执", 16384)
	go func() {
		done <- serve(ctx, l, func(context.Context, Binding, []byte) (agentflow.LocalReceipt, error) {
			return agentflow.LocalReceipt{}, errors.Join(agentflow.ErrConflict, errors.New(text))
		})
	}()
	result := make(chan error, 1)
	go func() {
		conn, err := dial()
		if err == nil {
			err = errors.Join(readLargeResponse(conn, text), conn.Close())
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Error(err)
		}
	case <-ctx.Done():
		t.Error("提前断线后未能读取完整回执")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("监听未响应取消")
	}
	checkExclusive()
	err = l.close()
	l = nil
	if err != nil {
		t.Fatal(err)
	}
	l, err = open()
	if err != nil {
		t.Fatalf("停机后未释放地址，%v", err)
	}
}

func readLargeResponse(conn io.ReadWriter, text string) error {
	raw := []byte(`{"binding":{"client":"test","sessionId":"session","workspace":"work"},"request":{}}`)
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(raw)))
	if _, err := io.Copy(conn, bytes.NewReader(append(frame, raw...))); err != nil {
		return err
	}
	var size uint32
	if err := binary.Read(conn, binary.BigEndian, &size); err != nil {
		return err
	}
	if size <= 65536 || size > maxFrame {
		return errors.New("响应未跨越管道缓冲区或长度异常")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(conn, data); err != nil {
		return err
	}
	var out response
	if agentflow.DecodeRequest(data, &out) != nil || out.Code != "conflict" || !strings.HasSuffix(out.Error, text) {
		return errors.New("未收到完整的冲突回执")
	}
	return nil
}
