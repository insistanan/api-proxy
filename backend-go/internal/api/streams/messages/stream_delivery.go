package messages

import (
	"errors"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// 有些上游将不同事件共用的结构体直接序列化。只删除不属于当前事件的顶层空占位，
// 不碰必需载荷、扩展字段和嵌套的 stop_reason、工具输入等业务数据。
func normalizeMessageEvent(event string) (string, error) {
	if !strings.Contains(event, "null") {
		return event, nil
	}
	var patchErr error
	result, _ := codec.RewriteSSEDataLines(event, func(payload string) (string, bool) {
		if patchErr != nil || !gjson.Valid(payload) {
			return "", false
		}
		root := gjson.Parse(payload)
		var required string
		switch root.Get("type").Str {
		case "message_start":
			required = "message"
		case "content_block_start":
			required = "content_block"
		case "content_block_delta", "message_delta":
			required = "delta"
		case "content_block_stop", "message_stop", "ping":
		default:
			return "", false
		}
		patched := payload
		for _, key := range []string{"message", "content_block", "delta"} {
			if key == required || root.Get(key).Raw != "null" {
				continue
			}
			patched, patchErr = sjson.Delete(patched, key)
			if patchErr != nil {
				return "", false
			}
		}
		return patched, patched != payload
	})
	return result, patchErr
}

func (ctx *Context) writeEvent(c *common.Context, w http.ResponseWriter, flusher http.Flusher, event string) error {
	event, err := normalizeMessageEvent(event)
	if err != nil {
		return err
	}
	common.MarkRequestLogFirstToken(c)
	if err := common.WriteStreamString(w, flusher, event); err != nil {
		ctx.ClientGone = true
		return err
	}
	ctx.trackDeliveredBlocks(event)
	return nil
}

// failStream 统一首事件、正文和读取失败的收尾，不把未完成工具调用补成可执行结果。
func (ctx *Context) failStream(c *common.Context, w http.ResponseWriter, flusher http.Flusher, envCfg *config.EnvConfig, err error) error {
	logPartialResponse(c, ctx, envCfg)
	if ctx.ClientGone || types.IsDownstreamWriteError(err) || c.Request.Context().Err() != nil {
		return err
	}
	if closeErr := ctx.closeDeliveredBlocks(w, flusher); closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if pipeline.ContentSafetyErrorFrom(err) != nil || pipeline.ContentSafetyHookErrorFrom(err) != nil {
		return err
	}
	return errors.Join(err, ctx.writeEvent(c, w, flusher, BuildStreamErrorEvent(err)))
}

func streamEventError(event string) error {
	if !IsStreamErrorEvent(event) {
		return nil
	}
	payload := event
	for line := range strings.SplitSeq(event, "\n") {
		if data, ok := codec.SSEDataJSON(line); ok {
			payload = data
			break
		}
	}
	return providers.NewUpstreamStreamFailedError(proxycore.IsUpstreamModelCapacityError([]byte(payload)), payload)
}

// 无 data 的控制帧和 ping 不能单独触发 HTTP 提交；未知业务载荷仍保留。
func isStreamControlEvent(event string) bool {
	for line := range strings.SplitSeq(event, "\n") {
		if data, ok := codec.SSEDataJSON(line); ok {
			if !gjson.Valid(data) {
				return false
			}
			kind := gjson.Get(data, "type")
			return kind.Type == gjson.String && kind.Str == "ping"
		}
	}
	return true
}
