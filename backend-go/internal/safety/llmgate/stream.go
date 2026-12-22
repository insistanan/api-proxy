package llmgate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
)

type boundedStream struct {
	io.Reader
	io.Closer
}

// 内部任务仍返回完整文本，但消费真实流式事件以记录首个文本增量。
func collectStream(ctx context.Context, response *http.Response, serviceType string, trace *callLogContext, started time.Time) (*types.ClaudeResponse, error) {
	provider := providers.GetProvider(serviceType)
	if provider == nil {
		return nil, fmt.Errorf("内部流式调用不支持协议 %q", serviceType)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	limited := &io.LimitedReader{R: response.Body, N: maxResponseBodyBytes + 1}
	body := &boundedStream{Reader: limited, Closer: response.Body}
	events, failures, err := provider.HandleStreamResponseCtx(ctx, body)
	if err != nil {
		return nil, err
	}
	result := &types.ClaudeResponse{}
	var text strings.Builder
	completed := false
	for events != nil || failures != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case err, open := <-failures:
			if !open {
				failures = nil
				continue
			}
			if err != nil {
				// 超额的最后一字节也可能让协议解析器先报告帧截断或缺少终态。
				if limited.N == 0 {
					return nil, fmt.Errorf("%w：内部调用流式响应超过大小上限: %w", codec.ErrResponseLimit, err)
				}
				return nil, err
			}
		case raw, open := <-events:
			if !open {
				events = nil
				continue
			}
			var event struct {
				Type         string                `json:"type"`
				Message      *types.ClaudeResponse `json:"message"`
				ContentBlock types.ClaudeContent   `json:"content_block"`
				Delta        struct {
					Text       string `json:"text"`
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage json.RawMessage `json:"usage"`
			}
			payload, ok := "", false
			for line := range strings.SplitSeq(raw, "\n") {
				if value, found := codec.SSEDataJSON(line); found {
					payload, ok = value, true
					break
				}
			}
			if !ok {
				continue
			}
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				return nil, fmt.Errorf("%w：解析内部流式事件失败: %w", codec.ErrInvalidEvent, err)
			}
			if event.Type == "error" {
				return nil, codec.FailedEvent("内部流式调用返回错误: ", payload)
			}
			if event.Message != nil {
				result.Usage = event.Message.Usage
			}
			if len(event.Usage) > 0 && string(event.Usage) != "null" {
				if result.Usage == nil {
					result.Usage = &types.Usage{}
				}
				if err := json.Unmarshal(event.Usage, result.Usage); err != nil {
					return nil, fmt.Errorf("%w：解析内部流式用量失败: %w", codec.ErrInvalidEvent, err)
				}
			}
			delta := event.Delta.Text
			if event.Type == "content_block_start" && event.ContentBlock.Type == "text" {
				delta = event.ContentBlock.Text
			}
			if delta != "" {
				if trace.firstTokenMs == 0 {
					trace.firstTokenMs = max(1, time.Since(started).Milliseconds())
				}
				if text.Len()+len(delta) > maxResponseBodyBytes {
					return nil, fmt.Errorf("%w：内部调用文本超过大小上限", codec.ErrResponseLimit)
				}
				text.WriteString(delta)
			}
			if event.Delta.StopReason != "" {
				result.StopReason = event.Delta.StopReason
			}
			if event.Type == "message_stop" {
				completed = true
			}
		}
	}
	if limited.N == 0 {
		return nil, fmt.Errorf("%w：内部调用流式响应超过大小上限", codec.ErrResponseLimit)
	}
	if !completed {
		return nil, fmt.Errorf("%w：内部调用流式响应未完整结束", codec.ErrStreamIncomplete)
	}
	result.Content = []types.ClaudeContent{{Type: "text", Text: text.String()}}
	return result, nil
}
