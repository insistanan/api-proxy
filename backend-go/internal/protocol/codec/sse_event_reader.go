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
	"sync"
)

type sseCompactScratch struct {
	in  []byte
	out bytes.Buffer
}

var sseCompactPool = sync.Pool{
	New: func() any {
		return &sseCompactScratch{in: make([]byte, 0, 512)}
	},
}

var sseBufioReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReader(nil)
	},
}

// SSEEvent 保留原始事件供透传，Data 只合并 SSE data 字段，不重编码 JSON。
type SSEEvent struct {
	Raw  string
	Name string
	Data string
}

// DataLine 将完整 JSON 载荷交给现有转换器，不让多行 data 被当作多个片段。
func (e SSEEvent) DataLine() (string, error) {
	return e.compactDataLine(nil)
}

func (e SSEEvent) compactDataLine(scratch *sseCompactScratch) (string, error) {
	if e.Data == "" {
		return "", nil
	}
	if strings.TrimSpace(e.Data) == SSEDoneMarker {
		return SSEDataLinePrefix + SSEDoneMarker, nil
	}
	pooled := false
	if scratch == nil {
		scratch = sseCompactPool.Get().(*sseCompactScratch)
		pooled = true
	}
	scratch.in = append(scratch.in[:0], e.Data...)
	scratch.out.Reset()
	scratch.out.WriteString(SSEDataLinePrefix)
	err := json.Compact(&scratch.out, scratch.in)
	var line string
	if err == nil {
		line = scratch.out.String()
	}
	if pooled {
		if cap(scratch.in) <= 64*1024 && scratch.out.Cap() <= 64*1024 {
			sseCompactPool.Put(scratch)
		}
	} else {
		if cap(scratch.in) > 64*1024 {
			scratch.in = nil
		}
		if scratch.out.Cap() > 64*1024 {
			scratch.out = bytes.Buffer{}
		}
	}
	if err != nil {
		return "", fmt.Errorf("%w，包含无效 JSON: %w", ErrInvalidEvent, err)
	}
	return line, nil
}

// DataLineWithReadError 允许没有末尾空行的完整终态，只有解析失败时才合并读错误。
func (e SSEEvent) DataLineWithReadError(readErr error) (string, error) {
	return e.dataLineWithReadErrorScratch(readErr, nil)
}

func (e SSEEvent) dataLineWithReadErrorScratch(readErr error, scratch *sseCompactScratch) (string, error) {
	line, err := e.compactDataLine(scratch)
	if err != nil && readErr != nil {
		return "", truncatedEventError(readErr)
	}
	return line, err
}

func truncatedEventError(readErr error) error {
	if errors.Is(readErr, io.EOF) {
		readErr = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("%w: %w", ErrTruncatedEvent, readErr)
}

// WithDataLine 用已校验的规范 data 行重建完整事件。
func (e SSEEvent) WithDataLine(data string) string {
	if data == "" {
		data = sseDataPrefix
	}
	// 快路径：标准 LF 格式且唯一 data 行已与目标完全一致时零分配原样返回。
	if strings.HasSuffix(e.Raw, "\n\n") && strings.IndexByte(e.Raw, '\r') < 0 {
		trimmed := e.Raw[:len(e.Raw)-2]
		if !strings.HasSuffix(trimmed, "\n") {
			dataLines := 0
			matched := false
			for line := range strings.SplitSeq(trimmed, "\n") {
				if strings.HasPrefix(line, sseDataPrefix) {
					dataLines++
					if dataLines > 1 {
						break
					}
					matched = line == data
				}
			}
			if dataLines == 1 && matched {
				return e.Raw
			}
		}
	}
	var result strings.Builder
	result.Grow(len(e.Raw) + 2)
	written := false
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
	ctx     context.Context
	reader  *bufio.Reader
	pooled  bool
	scratch sseCompactScratch
	event   SSEEvent
	err     error
}

func NewSSEEventReader(ctx context.Context, reader io.Reader) *SSEEventReader {
	br := sseBufioReaderPool.Get().(*bufio.Reader)
	br.Reset(reader)
	return &SSEEventReader{ctx: ctx, reader: br, pooled: true}
}

// Release 将内部 bufio.Reader 归还缓冲池并断开上游 reader 引用，建议在流结束时 defer 调用。
func (r *SSEEventReader) Release() {
	if r == nil || !r.pooled || r.reader == nil {
		return
	}
	r.reader.Reset(nil)
	sseBufioReaderPool.Put(r.reader)
	r.reader = nil
	r.pooled = false
	r.scratch = sseCompactScratch{}
}

// Reset 开始读取新输入并复用缓冲区。
func (r *SSEEventReader) Reset(reader io.Reader) {
	if r.reader == nil {
		r.reader = sseBufioReaderPool.Get().(*bufio.Reader)
		r.pooled = true
	}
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
	return r.event.dataLineWithReadErrorScratch(r.err, &r.scratch)
}

// DataError 供直接解析事件载荷的汇总器使用。
func (r *SSEEventReader) DataError(err error) error {
	return r.event.ResolveDataError(err, r.err)
}

// ResolveDataError 仅在最后一帧未读完且载荷无法解析时报告截断。
func (e SSEEvent) ResolveDataError(err, readErr error) error {
	if readErr != nil && e.Data != "" && e.Data != SSEDoneMarker && !json.Valid([]byte(e.Data)) {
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
	dataCount := 0
	dataStart, dataEnd := 0, 0
	nameStart, nameEnd := 0, 0
	needFallback := false

	err, captureErr := readSSEFrame(ctx, reader, func(fragment []byte, first, last bool) error {
		offset := raw.Len()
		raw.Write(fragment)
		if !first || !last {
			needFallback = true
			return nil
		}
		if needFallback {
			return nil
		}
		trimmed := trimLineEndingBytes(fragment)
		if bytes.HasPrefix(trimmed, []byte(sseDataPrefix)) {
			dataCount++
			if dataCount == 1 {
				payload := trimmed[len(sseDataPrefix):]
				lead, trail := trimSpaceBounds(payload)
				dataStart = offset + len(sseDataPrefix) + lead
				dataEnd = offset + len(sseDataPrefix) + trail
			} else {
				needFallback = true
			}
		} else if bytes.HasPrefix(trimmed, []byte("event:")) {
			namePart := trimmed[len("event:"):]
			lead, trail := trimSpaceBounds(namePart)
			nameStart = offset + len("event:") + lead
			nameEnd = offset + len("event:") + trail
		}
		return nil
	})
	if captureErr != nil {
		return SSEEvent{}, captureErr
	}
	if cancelErr := ctx.Err(); cancelErr != nil {
		return SSEEvent{}, cancelErr
	}
	rawStr := raw.String()
	event := SSEEvent{Raw: rawStr}
	if !needFallback {
		if dataCount == 1 && dataEnd >= dataStart {
			event.Data = rawStr[dataStart:dataEnd]
		}
		if nameEnd > nameStart {
			event.Name = rawStr[nameStart:nameEnd]
		}
	} else {
		parseMultilineEvent(&event)
	}
	observeUpstreamEvent(ctx, event)
	return event, err
}

func parseMultilineEvent(event *SSEEvent) {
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
}

func trimLineEndingBytes(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	if n := len(b); n > 0 && b[n-1] == '\r' {
		b = b[:n-1]
	}
	return b
}

func trimSpaceBounds(b []byte) (int, int) {
	start := 0
	for start < len(b) && isASCIISpace(b[start]) {
		start++
	}
	end := len(b)
	for end > start && isASCIISpace(b[end-1]) {
		end--
	}
	// 非 ASCII 空白交由标准 TrimSpace 精确处理（极罕见），此处快速返回后检查边界字节。
	if start < end && (b[start] >= 0x80 || b[end-1] >= 0x80) {
		trimmed := bytes.TrimSpace(b)
		if len(trimmed) == 0 {
			return 0, 0
		}
		idx := bytes.Index(b, trimmed)
		if idx >= 0 {
			return idx, idx + len(trimmed)
		}
	}
	return start, end
}

func isASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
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
					return fmt.Errorf("%w：SSE 事件名称过长", ErrResponseLimit)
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
					return fmt.Errorf("%w：SSE 事件超过大小限制（%d 字节）", ErrResponseLimit, maxBytes)
				}
				data.WriteByte('\n')
			}
		}
		if collect {
			if int64(len(fragment)) > maxBytes-int64(data.Len()) {
				return fmt.Errorf("%w：SSE 事件超过大小限制（%d 字节）", ErrResponseLimit, maxBytes)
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
