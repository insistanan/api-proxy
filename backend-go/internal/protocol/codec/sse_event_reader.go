package codec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// SSEEvent 保留原始事件供透传，Data 只合并 SSE data 字段，不重编码 JSON。
type SSEEvent struct {
	Raw  string
	Name string
	Data string
}

// DataLine 将完整 JSON 载荷交给现有转换器，不让多行 data 被当作多个片段。
func (e SSEEvent) DataLine() (string, error) {
	if e.Data == "" {
		return "", nil
	}
	if strings.TrimSpace(e.Data) == SSEDoneMarker {
		return SSEDataLinePrefix + SSEDoneMarker, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(e.Data)); err != nil {
		return "", fmt.Errorf("上游 SSE 事件包含无效 JSON: %w", err)
	}
	return SSEDataLinePrefix + compact.String(), nil
}

// DataLineWithReadError 允许没有末尾空行的完整终态，只有解析失败时才合并读错误。
func (e SSEEvent) DataLineWithReadError(readErr error) (string, error) {
	line, err := e.DataLine()
	if err != nil && readErr != nil {
		return "", truncatedEventError(readErr)
	}
	return line, err
}

func truncatedEventError(readErr error) error {
	if errors.Is(readErr, io.EOF) {
		readErr = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("上游 SSE 事件未接收完整，JSON 数据被截断: %w", readErr)
}

// WithDataLine 用已校验的规范 data 行重建完整事件。
func (e SSEEvent) WithDataLine(data string) string {
	var result strings.Builder
	result.Grow(len(e.Raw) + 2)
	written := false
	if data == "" {
		data = sseDataPrefix
	}
	for line := range strings.SplitSeq(strings.TrimRight(e.Raw, "\r\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, sseDataPrefix) {
			if written {
				continue
			}
			line = data
			written = true
		}
		result.WriteString(line)
		result.WriteByte('\n')
	}
	result.WriteByte('\n')
	return result.String()
}

// SSEEventReader 保留与最终事件同时出现的读取错误，交由协议终态判定处理。
type SSEEventReader struct {
	ctx    context.Context
	reader *bufio.Reader
	event  SSEEvent
	err    error
}

func NewSSEEventReader(ctx context.Context, reader io.Reader) *SSEEventReader {
	return &SSEEventReader{ctx: ctx, reader: bufio.NewReader(reader)}
}

// Reset 开始读取新输入并复用缓冲区。
func (r *SSEEventReader) Reset(reader io.Reader) {
	r.reader.Reset(reader)
	r.event, r.err = SSEEvent{}, nil
}

func (r *SSEEventReader) Scan() bool {
	if r.err != nil {
		return false
	}
	r.event, r.err = ReadSSEEvent(r.ctx, r.reader)
	return r.event.Raw != ""
}

func (r *SSEEventReader) Event() SSEEvent { return r.event }
func (r *SSEEventReader) DataLine() (string, error) {
	return r.event.DataLineWithReadError(r.err)
}

// DataError 供直接解析事件载荷的汇总器使用。
func (r *SSEEventReader) DataError(err error) error {
	return r.event.ResolveDataError(err, r.err)
}

// ResolveDataError 仅在最后一帧未读完且载荷无法解析时报告截断。
func (e SSEEvent) ResolveDataError(err, readErr error) error {
	if readErr != nil && e.Data != "" && !json.Valid([]byte(e.Data)) {
		return truncatedEventError(readErr)
	}
	if errors.Is(readErr, io.EOF) {
		return err
	}
	return errors.Join(err, readErr)
}

func (r *SSEEventReader) Err() error {
	if errors.Is(r.err, io.EOF) {
		return nil
	}
	return r.err
}

// ReadSSEEvent 每次只读取一个事件，无固定行长上限。
// EOF 或读取错误可与最后一个事件同时返回，调用方先判定事件再处理读错误。
func ReadSSEEvent(ctx context.Context, reader *bufio.Reader) (SSEEvent, error) {
	var raw strings.Builder
	err, captureErr := readSSEFrame(ctx, reader, func(fragment []byte, _, _ bool) error {
		raw.Write(fragment)
		return nil
	})
	if captureErr != nil {
		return SSEEvent{}, captureErr
	}
	if cancelErr := ctx.Err(); cancelErr != nil {
		return SSEEvent{}, cancelErr
	}
	event := SSEEvent{Raw: raw.String()}
	var data []string
	for field := range strings.SplitSeq(event.Raw, "\n") {
		field = strings.TrimSuffix(field, "\r")
		if payload, ok := ParseSSEDataLine(field); ok {
			data = append(data, payload)
		} else if name, ok := strings.CutPrefix(field, "event:"); ok {
			event.Name = strings.TrimSpace(name)
		}
	}
	event.Data = strings.Join(data, "\n")
	return event, err
}

// ReadBoundedSSEData 丢弃不相关的 data 字段，不保留 Raw；图片载荷可能跨多个缓冲区。
func ReadBoundedSSEData(ctx context.Context, reader *bufio.Reader, maxBytes int64, accept func(string) bool) (SSEEvent, error) {
	if maxBytes <= 0 {
		return SSEEvent{}, fmt.Errorf("SSE 事件大小限制必须为正数")
	}
	var event SSEEvent
	var data strings.Builder
	collect := false
	err, captureErr := readSSEFrame(ctx, reader, func(fragment []byte, first, last bool) error {
		if last {
			fragment = bytes.TrimSuffix(bytes.TrimSuffix(fragment, []byte("\n")), []byte("\r"))
		}
		if first {
			collect = false
			if name, ok := bytes.CutPrefix(fragment, []byte("event:")); ok {
				if !last || len(fragment) > 1024 {
					return fmt.Errorf("SSE 事件名称过长")
				}
				event.Name = strings.TrimSpace(string(name))
			}
			part, isData := bytes.CutPrefix(fragment, []byte(sseDataPrefix))
			if !isData || !accept(event.Name) {
				return nil
			}
			collect = true
			fragment = bytes.TrimPrefix(part, []byte(" "))
			if data.Len() > 0 {
				if int64(data.Len()) >= maxBytes {
					return fmt.Errorf("SSE 事件超过大小限制（%d 字节）", maxBytes)
				}
				data.WriteByte('\n')
			}
		}
		if collect {
			if int64(len(fragment)) > maxBytes-int64(data.Len()) {
				return fmt.Errorf("SSE 事件超过大小限制（%d 字节）", maxBytes)
			}
			data.Write(fragment)
		}
		return nil
	})
	if captureErr != nil {
		return SSEEvent{}, captureErr
	}
	event.Data = data.String()
	return event, err
}

func readSSEFrame(ctx context.Context, reader *bufio.Reader, visit func(fragment []byte, first, last bool) error) (readErr, captureErr error) {
	first := true
	for {
		if err := ctx.Err(); err != nil {
			return err, nil
		}
		fragment, err := reader.ReadSlice('\n')
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr, nil
		}
		last := err != bufio.ErrBufferFull
		if visitErr := visit(fragment, first, last); visitErr != nil {
			return nil, visitErr
		}
		if last && (err != nil || first && len(bytes.TrimRight(fragment, "\r\n")) == 0) {
			return err, nil
		}
		first = last
	}
}
