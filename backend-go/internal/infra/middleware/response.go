package middleware

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Response 区分待发送状态与已交付响应，避免把 SSE 准备阶段当作已交付。
type Response struct {
	http.ResponseWriter
	status  int
	written bool
}

// Track 让中间件与交付层共享提交状态。
func Track(w http.ResponseWriter) *Response {
	if tracked, ok := w.(*Response); ok {
		return tracked
	}
	return &Response{ResponseWriter: w, status: http.StatusOK}
}

func (w *Response) Status() int                 { return w.status }
func (w *Response) Written() bool               { return w.written }
func (w *Response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *Response) SetStatus(status int) {
	if !w.written {
		w.status = status
	}
}
func (w *Response) WriteHeader(status int) {
	if w.written {
		return
	}
	w.ResponseWriter.WriteHeader(status)
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.status, w.written = status, true
	}
}
func (w *Response) Write(b []byte) (int, error) {
	if !w.written {
		w.WriteHeader(w.status)
	}
	return w.ResponseWriter.Write(b)
}
func (w *Response) FlushError() error {
	if !w.written {
		w.WriteHeader(w.status)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}
func (w *Response) Flush() {
	if err := w.FlushError(); err != nil {
		slog.Warn("[HTTP-交付] 刷新响应失败", "status", w.status)
	}
}

func (w *Response) JSON(status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		slog.Error("[HTTP-编码] JSON 响应编码失败", "status", status)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Data(status, "application/json; charset=utf-8", body)
}
func (w *Response) Data(status int, contentType string, body []byte) {
	if w.Header().Get("Content-Type") == "" && contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(status)
	if status == http.StatusNoContent || status == http.StatusNotModified || status < 200 {
		return
	}
	if n, err := w.Write(body); err != nil || n != len(body) {
		slog.Warn("[HTTP-交付] 写入响应失败", "status", status)
	}
}
