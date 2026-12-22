package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/streammode"
	"insistanan/api-proxy/internal/storage/logger"
)

func insightsReplyText(ctx context.Context, entry logger.TrafficLog) (string, error) {
	body := strings.TrimSpace(entry.Body)
	// 合成器解析失败时 stream_synth 也可能存放原始 SSE。
	isSSE := strings.HasPrefix(body, "data:") ||
		(strings.HasPrefix(body, "event:") || strings.HasPrefix(body, ":") || strings.HasPrefix(body, "id:") || strings.HasPrefix(body, "retry:")) && strings.Contains(body, "\ndata:")
	if isSSE {
		protocol, err := insightsReplyStreamProtocol(ctx, body)
		if err != nil {
			return "", err
		}
		encoded, err := streammode.ResponseSSEToJSON(ctx, protocol, strings.NewReader(body), int64(len(body)))
		if err != nil {
			return "", fmt.Errorf("汇总末轮响应流失败: %w", err)
		}
		return insights.ResponseText(encoded)
	}
	if entry.Phase == logger.PhaseStreamSynth {
		// 旧合成日志保存的是模型正文，哪怕正文恰好是 JSON，也不能再次拆解。
		// GetSynthesizedContent 在正文之后追加这些工具展示行；不把参数带入素材。
		if strings.HasPrefix(body, "Tool Call: ") {
			return "", nil
		}
		text, _, _ := strings.Cut(body, "\nTool Call: ")
		return strings.TrimSpace(text), nil
	}
	return insights.ResponseText([]byte(body))
}

func insightsReplyStreamProtocol(ctx context.Context, body string) (string, error) {
	reader := codec.NewSSEEventReader(ctx, strings.NewReader(body))
	defer reader.Release()
	for reader.Scan() {
		data := reader.Event().Data
		if data == "" || data == codec.SSEDoneMarker {
			continue
		}
		if !gjson.Valid(data) {
			return "", fmt.Errorf("末轮响应流包含无效 JSON 事件")
		}
		root := gjson.Parse(data)
		switch kind := root.Get("type").String(); {
		case strings.HasPrefix(kind, "response."):
			return "responses", nil
		case strings.HasPrefix(kind, "message_") || strings.HasPrefix(kind, "content_block_") || kind == "ping":
			return "claude", nil
		case root.Get("choices").IsArray():
			return "openai", nil
		case root.Get("candidates").IsArray():
			return "gemini", nil
		}
	}
	if err := reader.Err(); err != nil {
		return "", fmt.Errorf("读取末轮响应流失败: %w", err)
	}
	return "", fmt.Errorf("无法识别末轮响应流协议")
}
