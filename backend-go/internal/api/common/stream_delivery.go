package common

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"unsafe"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func writeBytesRaw(w io.Writer, body []byte) error {
	n, err := w.Write(body)
	if err == nil && n != len(body) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return &types.DownstreamWriteError{Err: err}
	}
	return nil
}

func flushStreamWriter(w io.Writer, flusher http.Flusher) error {
	if flusher == nil {
		return nil
	}
	responseWriter, ok := w.(http.ResponseWriter)
	if !ok {
		flusher.Flush()
		return nil
	}
	if err := http.NewResponseController(responseWriter).Flush(); err != nil {
		return &types.DownstreamWriteError{Err: err}
	}
	return nil
}

// WriteStream 将写入、短写和可获取的刷新错误标记为下游故障。
func WriteStream(w io.Writer, flusher http.Flusher, body []byte) error {
	if err := writeBytesRaw(w, body); err != nil {
		return err
	}
	return flushStreamWriter(w, flusher)
}

// WriteStreamString 无拷贝写出字符串到流式下游；io.Writer 契约禁止修改或保留入参切片。
func WriteStreamString(w io.Writer, flusher http.Flusher, body string) error {
	var b []byte
	if len(body) > 0 {
		b = unsafe.Slice(unsafe.StringData(body), len(body))
	}
	return WriteStream(w, flusher, b)
}

// WriteJSONResponse 保留普通响应交付失败，供编排层记录下游故障。
func WriteJSONResponse(c *Context, status int, body []byte) error {
	MarkRequestLogFirstToken(c)
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Status(status)
	return WriteStream(c.Writer, nil, body)
}

func WriteUpstreamJSON(c *Context, resp *http.Response, status int, body []byte) error {
	upstreamreq.ForwardResponseHeaders(resp.Header, c.Writer)
	return WriteJSONResponse(c, status, body)
}

// SetSSEHeaders 统一禁止缓存流式响应，并声明 UTF-8 字符集避免管理台与代理入口出现差异。
func SetSSEHeaders(c *Context) {
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache, no-store")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
}

// OpenUpstreamStream manages the original body and any decoded reader as one lifecycle.
func OpenUpstreamStream(c *Context, resp *http.Response, protocol string) (func(), error) {
	body := resp.Body
	stopVeto := pipeline.BindAttachedStreamVeto(ProxyContext(c), body)
	stopBody := codec.BindStreamBody(c.Request.Context(), body)
	wrapper, err := DecodeUpstreamStream(c, resp, protocol)
	if err != nil {
		stopBody()
		stopVeto()
		return nil, err
	}
	return func() {
		if wrapper != nil {
			CloseUpstreamStream(wrapper, protocol)
		}
		stopBody()
		stopVeto()
	}, nil
}

// DecodeUpstreamStream 兼容无视 Accept-Encoding: identity 的上游。调用方负责关闭返回的解压 reader。
func DecodeUpstreamStream(c *Context, resp *http.Response, protocol string) (io.ReadCloser, error) {
	encoding := codec.GetContentEncoding(resp.Header)
	if encoding == "" {
		return nil, nil
	}
	log.Printf("[%s-Stream] 警告: 上游流式响应包含 Content-Encoding: %s，尝试流式解压", protocol, encoding)
	body, wrapped, err := codec.WrapStreamReaderIfNeeded(resp)
	if err != nil {
		if contextErr := c.Request.Context().Err(); contextErr != nil {
			return nil, contextErr
		}
		return nil, fmt.Errorf("%w (%s 流式 %s): %w", codec.ErrResponseDecode, protocol, encoding, err)
	}
	if !wrapped {
		return nil, nil
	}
	resp.Body = body
	upstreamreq.StripEntityHeadersForRebuiltBody(resp.Header)
	return body, nil
}

func CloseUpstreamStream(body io.Closer, protocol string) {
	if err := body.Close(); err != nil {
		log.Printf("[%s-Stream] 警告: 关闭流式解压 Reader 失败: %v", protocol, err)
	}
}

// VerifyUpstreamSSE 优先报告内容否决，再检查读取错误与协议终态。
func VerifyUpstreamSSE(c *Context, completed bool, readErr error) error {
	if err := pipeline.AttachedStreamVetoError(ProxyContext(c)); err != nil {
		return err
	}
	return codec.CheckStreamCompletion(c.Request.Context(), completed, readErr)
}

func DeliverRestoredSSE(c *Context, wire, suffix string, markFirstToken bool) error {
	event, err := pipeline.RestoreAttachedSSEEvent(ProxyContext(c), wire)
	if err != nil {
		return err
	}
	return WriteRestoredSSE(c, event, suffix, markFirstToken)
}

func WriteRestoredSSE(c *Context, event, suffix string, markFirstToken bool) error {
	if event == "" {
		return nil
	}
	if markFirstToken {
		MarkRequestLogFirstToken(c)
	}
	if suffix == "" {
		return WriteStreamString(c.Writer, c.Writer, event)
	}
	if err := writeBytesRaw(c.Writer, unsafe.Slice(unsafe.StringData(event), len(event))); err != nil {
		return err
	}
	return WriteStreamString(c.Writer, c.Writer, suffix)
}

func FinishUpstreamSSE(c *Context, completed bool, readErr error) error {
	if err := VerifyUpstreamSSE(c, completed, readErr); err != nil {
		return err
	}
	return FlushStreamRestoration(c)
}

func FlushStreamRestoration(c *Context) error {
	safety := ProxyContext(c)
	events, err := pipeline.DrainAttachedStreamRestoration(safety)
	if err != nil {
		return err
	}
	for _, event := range events {
		if err := WriteStreamString(c.Writer, c.Writer, event); err != nil {
			return err
		}
	}
	return pipeline.FlushAttachedStreamHooks(safety)
}

// ReportStreamFailure 只为已经开始交付的流发送一次失败事件。
// 安全错误由编排层按绑定的协议处理；未提交的响应仍可由上层决定重试。
func ReportStreamFailure(c *Context, protocol string, err error) error {
	if err == nil || !c.Writer.Written() || c.Request.Context().Err() != nil ||
		types.IsDownstreamWriteError(err) || pipeline.ContentSafetyErrorFrom(err) != nil ||
		pipeline.ContentSafetyHookErrorFrom(err) != nil {
		return err
	}
	detail := map[string]interface{}{"type": "upstream_error", "message": err.Error()}
	var payload interface{}
	eventName := ""
	switch protocol {
	case "chat":
		payload = map[string]interface{}{"error": detail}
	case "responses":
		eventName = "error"
		payload = map[string]interface{}{"type": "error", "code": "upstream_error", "message": err.Error()}
	case "gemini":
		payload = map[string]interface{}{"error": map[string]interface{}{
			"code": http.StatusBadGateway, "status": "UNAVAILABLE", "message": err.Error(),
		}}
	case "images":
		eventName = "error"
		payload = map[string]interface{}{"type": "error", "error": detail}
	default:
		return errors.Join(err, fmt.Errorf("流错误通知不支持协议 %q", protocol))
	}
	body, encodeErr := json.Marshal(payload)
	if encodeErr != nil {
		return errors.Join(err, encodeErr)
	}
	event := "\ndata: " + string(body) + "\n\n"
	if eventName != "" {
		event = "\nevent: " + eventName + "\ndata: " + string(body) + "\n\n"
	}
	return errors.Join(err, WriteStreamString(c.Writer, c.Writer, event))
}
