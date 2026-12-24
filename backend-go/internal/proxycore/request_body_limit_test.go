package proxycore

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type drainTestPort struct {
	ResponsePort
	deadline time.Time
}

func (p *drainTestPort) SetReadDeadline(value time.Time) error {
	p.deadline = value
	return nil
}

func TestReadRequestBody_BoundedDrain(t *testing.T) {
	for _, tc := range []struct {
		name       string
		length     int64
		protocol   int
		connection string
		unread     int
	}{
		{"small", 32, 1, "", 0},
		{"at limit", 9 + maxOversizedBodyDrainBytes, 1, "", 0},
		{"large", 10 + maxOversizedBodyDrainBytes, 1, "close", maxOversizedBodyDrainBytes + 1},
		{"chunked", -1, 1, "close", 23},
		{"http2", 32, 2, "", 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c := createProxyTestContext(w)
			port := &drainTestPort{ResponsePort: c.Writer}
			c.Writer = port
			body := strings.NewReader(strings.Repeat("x", int(max(tc.length, 32))))
			c.Request.ProtoMajor = tc.protocol
			c.Request.Body, c.Request.ContentLength = io.NopCloser(body), tc.length
			if _, err := ReadRequestBody(c, 8); err == nil || w.Code != http.StatusRequestEntityTooLarge || w.Header().Get("Connection") != tc.connection {
				t.Fatalf("status=%d headers=%v err=%v", w.Code, w.Header(), err)
			}
			if body.Len() != tc.unread {
				t.Fatalf("剩余正文=%d，期望=%d", body.Len(), tc.unread)
			}
			if tc.connection == "close" {
				if port.deadline.IsZero() || port.deadline.After(time.Now()) {
					t.Fatalf("放弃复用时应立即停止读取，期限=%v", port.deadline)
				}
			} else if !port.deadline.IsZero() {
				t.Fatalf("不可残留连接读取期限: %v", port.deadline)
			}
		})
	}
}
