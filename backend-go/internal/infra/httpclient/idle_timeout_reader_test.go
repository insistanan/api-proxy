package httpclient

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type idleReadResult struct {
	n   int
	err error
	at  time.Duration
}

func startIdleRead(reader io.Reader, started time.Time) <-chan idleReadResult {
	results := make(chan idleReadResult, 1)
	go func() {
		n, err := reader.Read(make([]byte, 16))
		results <- idleReadResult{n: n, err: err, at: time.Since(started)}
	}()
	return results
}

func TestPhasedIdleTimeoutReaderSwitchesDeadlineDuringPendingRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		// steps 按顺序推进虚拟时间并切换阶段；dataAt 为零表示上游一直沉默。
		steps   []func(*StreamIdleControl) time.Duration
		dataAt  time.Duration
		wantErr bool
		wantAt  time.Duration
	}{
		{
			name:    "进入正文后按正文超时中止",
			steps:   []func(*StreamIdleControl) time.Duration{func(c *StreamIdleControl) time.Duration { c.EnterContent(); return 0 }},
			wantErr: true, wantAt: time.Minute,
		},
		{
			name: "读取中途进入正文按本次读取起点计时",
			steps: []func(*StreamIdleControl) time.Duration{
				func(*StreamIdleControl) time.Duration { return 30 * time.Second },
				func(c *StreamIdleControl) time.Duration { c.EnterContent(); return 0 },
			},
			wantErr: true, wantAt: time.Minute,
		},
		{
			name: "已超出正文期限时进入正文立即中止",
			steps: []func(*StreamIdleControl) time.Duration{
				func(*StreamIdleControl) time.Duration { return 90 * time.Second },
				func(c *StreamIdleControl) time.Duration { c.EnterContent(); return 0 },
			},
			wantErr: true, wantAt: 90 * time.Second,
		},
		{
			name: "离开正文后恢复基础超时",
			steps: []func(*StreamIdleControl) time.Duration{
				func(c *StreamIdleControl) time.Duration { c.EnterContent(); return 45 * time.Second },
				func(c *StreamIdleControl) time.Duration { c.LeaveContent(); return 0 },
			},
			dataAt: 10 * time.Minute, wantAt: 10 * time.Minute,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pipeReader, pipeWriter := io.Pipe()
				defer pipeWriter.Close()
				control := newStreamIdleControl()
				reader := newIdleTimeoutReader(pipeReader, time.Hour, time.Minute, control, "Test")
				defer reader.Close()
				started := time.Now()
				results := startIdleRead(reader, started)
				synctest.Wait()
				for _, step := range tc.steps {
					if wait := step(control); wait > 0 {
						time.Sleep(wait)
					}
					synctest.Wait()
				}
				if tc.dataAt > 0 {
					time.Sleep(tc.dataAt - time.Since(started))
					_, err := pipeWriter.Write([]byte("data"))
					require.NoError(t, err)
				}
				result := <-results
				require.Equal(t, tc.wantAt, result.at)
				if tc.wantErr {
					require.ErrorIs(t, result.err, ErrStreamIdleTimeout)
					return
				}
				require.NoError(t, result.err)
				require.Equal(t, 4, result.n)
			})
		})
	}
}

// Send 登记的阶段控制要能经 resp.Request 取回，且真实连接在正文阶段按正文超时断开。
func TestSendStreamContentIdleTimeoutThroughRealTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()

	request, err := http.NewRequest(http.MethodPost, server.URL, nil)
	require.NoError(t, err)
	resp, err := Send(request, SendOptions{
		IsStream: true, ResponseHeaderTimeout: 5 * time.Second,
		StreamIdleTimeout: time.Minute, StreamContentIdleTimeout: 200 * time.Millisecond,
	})
	require.NoError(t, err)
	defer resp.Body.Close()

	control := StreamIdleControlOf(resp)
	require.NotNil(t, control)
	buffer := make([]byte, 64)
	n, err := resp.Body.Read(buffer)
	require.NoError(t, err)
	require.Equal(t, "data: first\n\n", string(buffer[:n]))

	control.EnterContent()
	started := time.Now()
	_, err = resp.Body.Read(buffer)
	require.ErrorIs(t, err, ErrStreamIdleTimeout)
	require.Less(t, time.Since(started), 5*time.Second)
}

func TestStreamIdleTimeout_ProgressResetsBudgetBeyondTotalDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pipeReader, pipeWriter := io.Pipe()
		defer pipeWriter.Close()
		reader := newIdleTimeoutReader(pipeReader, time.Minute, 0, nil, "Test")
		defer reader.Close()
		go func() {
			for i := 0; i < 5; i++ {
				time.Sleep(40 * time.Second)
				if _, err := pipeWriter.Write([]byte("delta")); err != nil {
					return
				}
			}
		}()
		buffer := make([]byte, 16)
		started := time.Now()
		for i := 0; i < 5; i++ {
			n, err := reader.Read(buffer)
			require.NoError(t, err, "持续有增量的长流不能被总时长截断")
			require.Equal(t, "delta", string(buffer[:n]))
		}
		require.Equal(t, 200*time.Second, time.Since(started))
		_, err := reader.Read(buffer)
		require.ErrorIs(t, err, ErrStreamIdleTimeout)
		require.Equal(t, 260*time.Second, time.Since(started), "只有最后一次进展之后静默满预算才取消")
	})
}

func TestStreamReadFailure_ReportsLastDataAndPreservesNetworkCause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pipeReader, pipeWriter := io.Pipe()
		defer pipeWriter.Close()
		reader := newIdleTimeoutReader(pipeReader, 2*time.Minute, time.Minute, nil, "Test")
		defer reader.Close()
		go func() {
			_, _ = pipeWriter.Write([]byte("first"))
		}()
		buffer := make([]byte, 16)
		n, err := reader.Read(buffer)
		require.NoError(t, err)
		require.Equal(t, "first", string(buffer[:n]))
		failure := &net.OpError{Op: "read", Net: "tcp4", Err: fmt.Errorf("wsarecv: connection failed")}
		go func() {
			time.Sleep(40 * time.Second)
			_ = pipeWriter.CloseWithError(failure)
		}()
		_, err = reader.Read(buffer)
		require.ErrorIs(t, err, failure)
		require.NotErrorIs(t, err, ErrStreamIdleTimeout, "操作系统断流不能伪装成网关空闲超时")
		require.ErrorContains(t, err, "已接收 5 字节")
		require.ErrorContains(t, err, "连续 40s 未收到数据")
		require.ErrorContains(t, err, "空闲上限 2m0s")
		var networkError *net.OpError
		require.ErrorAs(t, err, &networkError)
	})
}

type interruptedRead struct{ cause error }

func (r interruptedRead) Read(p []byte) (int, error) {
	return copy(p, "partial"), r.cause
}

func TestStreamReadFailure_ReportsBytesReturnedWithError(t *testing.T) {
	failure := fmt.Errorf("stream reset")
	reader := newIdleTimeoutReader(io.NopCloser(interruptedRead{failure}), time.Minute, 0, nil, "Test")
	defer reader.Close()
	buffer := make([]byte, 16)
	n, err := reader.Read(buffer)
	require.Equal(t, "partial", string(buffer[:n]))
	require.ErrorIs(t, err, failure)
	require.ErrorIs(t, err, ErrStreamRead)
	require.ErrorContains(t, err, "本次读取返回 7 字节并同时报错")
	require.NotContains(t, err.Error(), "连续 0s")
	n, next := reader.Read(buffer)
	require.Zero(t, n)
	require.ErrorIs(t, next, failure)
}

func TestIdleReader_CloseInterruptsPendingRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pipe, writer := io.Pipe()
		defer writer.Close()
		reader := newIdleTimeoutReader(pipe, time.Minute, 0, nil, "Test")
		started := time.Now()
		result := startIdleRead(reader, started)
		synctest.Wait()
		require.NoError(t, reader.Close())
		require.NoError(t, reader.Close())
		got := <-result
		require.ErrorIs(t, got.err, io.ErrClosedPipe)
		require.Zero(t, got.at)
	})
}

func TestIdleReader_CommentsAcrossReadsDoNotResetTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pipe, writer := io.Pipe()
		defer writer.Close()
		reader := newIdleTimeoutReader(pipe, time.Minute, 0, nil, "Test")
		defer reader.Close()
		started := time.Now()
		for _, part := range []string{":", " ping\r", "\n\r\n"} {
			result := startIdleRead(reader, started)
			time.Sleep(15 * time.Second)
			_, err := io.WriteString(writer, part)
			require.NoError(t, err)
			require.NoError(t, (<-result).err)
		}
		got := <-startIdleRead(reader, started)
		require.ErrorIs(t, got.err, ErrStreamIdleTimeout)
		require.Equal(t, time.Minute, got.at)
	})
}

func BenchmarkStreamChunkRead(b *testing.B) {
	chunk := []byte("data: {\"type\":\"content_block_delta\"}\n\n")
	input := bytes.NewReader(chunk)
	reader := newIdleTimeoutReader(io.NopCloser(input), time.Minute, 0, nil, "Benchmark")
	defer reader.Close()
	buffer := make([]byte, 4096)
	b.ReportAllocs()
	for b.Loop() {
		input.Reset(chunk)
		if n, err := reader.Read(buffer); err != nil || n != len(chunk) {
			b.Fatalf("read %d bytes: %v", n, err)
		}
	}
}

func TestSendWithoutContentIdleTimeoutHasNoPhaseControl(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: done\n\n")
	}))
	defer server.Close()

	request, err := http.NewRequest(http.MethodPost, server.URL, nil)
	require.NoError(t, err)
	resp, err := Send(request, SendOptions{IsStream: true, ResponseHeaderTimeout: 5 * time.Second, StreamIdleTimeout: time.Minute})
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Nil(t, StreamIdleControlOf(resp))
}
