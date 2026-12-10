package providers

import (
	"context"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/types"
	"io"
)

// RequestBuilder 以显式输入构造上游请求，HTTP 解析由调用方负责。
type RequestBuilder interface {
	BuildRequest(input RequestInput, upstream conversion.ConversionSource, apiKey string) (*RequestOutcome, error)
}

// Provider 构造 Messages 上游请求，并将回包转换为 Messages 协议。
type Provider interface {
	RequestBuilder

	// ConvertToClaudeResponse 将提供商响应转换为 Claude 响应
	ConvertToClaudeResponse(providerResp *types.ProviderResponse) (*types.ClaudeResponse, error)

	// HandleStreamResponseCtx 处理流式响应（带 context，客户端断连可中止，避免 goroutine/连接泄漏）
	// ctx 用于监听客户端断开：生产 goroutine 在向 eventChan 发送事件时 select ctx.Done()，
	// 一旦消费者离开（客户端断连）立即停止读取上游并退出，杜绝"缓冲写满后永久阻塞"。
	HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error)
}

// GetProvider 根据服务类型获取提供商
func GetProvider(serviceType string) Provider {
	switch serviceType {
	case "openai":
		return &OpenAIProvider{}
	case "gemini":
		return &GeminiProvider{}
	case "claude":
		return &ClaudeProvider{}
	case "responses":
		return &MessagesResponsesProvider{}
	default:
		return nil
	}
}
