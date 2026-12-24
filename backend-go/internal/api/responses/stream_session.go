package responses

import (
	"context"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/types"
)

// 交付层仅解码完整 SSE；条目和分片归并由协议层公共收集器负责。
type responsesStreamSessionCollector struct {
	output        *respitems.ResponsesOutputCollector
	source        strings.Reader
	reader        *codec.SSEEventReader
	err           error
	maxEventBytes int64
}

func newResponsesStreamSessionCollector(maxBytes int64) *responsesStreamSessionCollector {
	c := &responsesStreamSessionCollector{output: respitems.NewResponsesOutputCollector(), maxEventBytes: maxBytes}
	// 本地重读已交付的事件，不重复触发上游观测，也不受客户端断连影响。
	c.reader = codec.NewSSEEventReaderWithLimit(context.Background(), &c.source, maxBytes)
	return c
}

// singleSSEDataPayload 在事件仅含单条 data 行且无嵌套事件分隔时直接返回其载荷，避免每包重置 SSEEventReader。
func singleSSEDataPayload(event string) (string, bool) {
	var payload string
	found := false
	rest := event
	for len(rest) > 0 {
		var line string
		if idx := strings.IndexByte(rest, '\n'); idx >= 0 {
			line = rest[:idx]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = ""
		}
		if p, ok := codec.ParseSSEDataLine(line); ok {
			if found {
				return "", false
			}
			payload = p
			found = true
		}
	}
	return payload, found
}

func (c *responsesStreamSessionCollector) consumeEvent(event string) {
	if c.err != nil {
		return
	}
	// 较长输入可能含多个事件，交给完整读取器逐帧判断，单行快路径不能绕过预算。
	if int64(len(event)) <= c.maxEventBytes {
		if payload, ok := singleSSEDataPayload(event); ok {
			if payload != "" && payload != codec.SSEDoneMarker {
				c.err = c.output.ConsumeJSON(payload)
			}
			return
		}
	}
	c.source.Reset(event)
	defer c.source.Reset("")
	reader := c.reader
	reader.Reset(&c.source)
	for reader.Scan() {
		payload := reader.Event().Data
		if payload == "" || payload == codec.SSEDoneMarker {
			continue
		}
		if err := c.output.ConsumeJSON(payload); err != nil {
			c.err = err
			return
		}
	}
	c.err = reader.Err()
}
func (c *responsesStreamSessionCollector) Err() error { return c.err }
func (c *responsesStreamSessionCollector) Items() []types.ResponsesItem {
	items, err := c.output.Items()
	if err != nil {
		c.err = err
	}
	return items
}
