package responses

import (
	"context"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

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

// 先归并已交付且完成安全还原的片段，再用同一份会话输出补全客户端终态。
func (c *responsesStreamSessionCollector) consumeTerminal(event string) (string, error) {
	c.consumeEvent(event)
	if c.err != nil {
		return "", c.err
	}
	var patchErr error
	patched, changed := codec.RewriteSSEDataLines(event, func(payload string) (string, bool) {
		if patchErr != nil || gjson.Get(payload, "type").Str != "response.completed" ||
			gjson.Get(payload, "response.output").Type != gjson.Null {
			return "", false
		}
		items, err := c.output.Items()
		if err != nil {
			patchErr = err
			return "", false
		}
		result, err := sjson.Set(payload, "response.output", items)
		patchErr = err
		return result, err == nil
	})
	if patchErr != nil {
		return "", fmt.Errorf("补全 Responses 终态失败: %w", patchErr)
	}
	if changed && int64(len(patched)) > c.maxEventBytes {
		return "", fmt.Errorf("补全后的 Responses 终态超过单事件上限 %d 字节", c.maxEventBytes)
	}
	return patched, nil
}

func (c *responsesStreamSessionCollector) Err() error { return c.err }
func (c *responsesStreamSessionCollector) Items() []types.ResponsesItem {
	items, err := c.output.Items()
	if err != nil {
		c.err = err
	}
	return items
}
