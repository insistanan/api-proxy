package messages

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// firstSSEDataPayload 提取首个非空、非 [DONE] 的 data 行载荷，避免为普通 delta 分配切片或 map。
func firstSSEDataPayload(event string) (string, bool) {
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
		payload, isData := codec.ParseSSEDataLine(line)
		if !isData {
			continue
		}
		if payload == "" || payload == codec.SSEDoneMarker {
			return "", false
		}
		return payload, true
	}
	return "", false
}

// tryFastProcessContentBlockDelta 为常规 content_block_delta 提供零 map 反射的 gjson 快路径。
// 遇到包含 usage/content_block/Unicode 转义键或非标准 JSON 的事件时返回 handled=false 回退通用路径。
func (ctx *Context) tryFastProcessContentBlockDelta(
	c *gin.Context,
	w gin.ResponseWriter,
	flusher http.Flusher,
	event string,
) (bool, error) {
	payload, ok := firstSSEDataPayload(event)
	if !ok || strings.Contains(payload, `"usage"`) || strings.Contains(payload, `"content_block"`) || strings.Contains(payload, `\u`) {
		return false, nil
	}
	if !gjson.Valid(payload) {
		return false, nil
	}
	root := gjson.Parse(payload)
	if !root.IsObject() || root.Get("type").Str != "content_block_delta" {
		return false, nil
	}
	if !ctx.SeenMessageStart {
		return true, fmt.Errorf("Messages 流在 message_start 前收到 content_block_delta")
	}

	safety := common.SafetyContext(c)
	delta := root.Get("delta")
	if delta.IsObject() {
		deltaType := delta.Get("type").Str
		if deltaType == "text_delta" {
			ctx.IdleControl.EnterContent()
		}

		// 提取常用 delta 字段一次，同时服务推理缓存、输出 token 估算与流式安全检查。
		var textVal, partialJSON string
		if t := delta.Get("text"); t.Type == gjson.String {
			textVal = t.Str
			if textVal != "" {
				mustWriteString(&ctx.OutputEstimate, textVal)
				if deltaType == "text_delta" {
					ctx.ResponseText.WriteString(textVal)
				}
			}
		}
		if deltaType == "thinking_delta" {
			if th := delta.Get("thinking"); th.Type == gjson.String && th.Str != "" {
				ctx.Reasoning.WriteString(th.Str)
			}
		}
		if p := delta.Get("partial_json"); p.Type == gjson.String {
			partialJSON = p.Str
			if partialJSON != "" {
				mustWriteString(&ctx.OutputEstimate, partialJSON)
				if deltaType == "input_json_delta" {
					idx := int(root.Get("index").Int())
					if ctx.ToolCalls == nil {
						ctx.ToolCalls = make(map[int]*StreamToolCall)
					}
					call := ctx.ToolCalls[idx]
					if call == nil {
						call = &StreamToolCall{}
						ctx.ToolCalls[idx] = call
					}
					call.Arguments.WriteString(partialJSON)
				}
			}
		}

		safetyText := textVal
		if deltaType == "compaction_delta" {
			if cc := delta.Get("content"); cc.Type == gjson.String && cc.Str != "" {
				if safetyText == "" {
					safetyText = cc.Str
				} else {
					safetyText = cc.Str + safetyText
				}
			}
		}
		if safetyText != "" {
			if err := pipeline.FeedAttachedStreamText(safety, safetyText); err != nil {
				return true, err
			}
		}
		if partialJSON != "" {
			key := "messages.content_block.default"
			if idxRes := root.Get("index"); idxRes.Exists() {
				if idxRes.Type == gjson.String {
					key = "messages.content_block." + strings.TrimSpace(idxRes.Str)
				} else {
					key = "messages.content_block." + strings.TrimSpace(idxRes.Raw)
				}
			}
			if err := pipeline.FeedAttachedStreamToolArgumentsForKey(safety, key, partialJSON, ""); err != nil {
				return true, err
			}
		}
	}

	eventToSend, err := pipeline.RestoreAttachedSSEEvent(safety, event)
	if err != nil {
		return true, err
	}
	if eventToSend == "" {
		return true, nil
	}
	return true, ctx.writeEvent(c, w, flusher, eventToSend)
}
