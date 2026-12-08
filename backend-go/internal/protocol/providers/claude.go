package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/prompt"
	"insistanan/api-proxy/internal/protocol/types"
	"io"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ClaudeProvider Claude 提供商（直接透传）
type ClaudeProvider struct{}

// redirectModelInBody 仅修改请求体中的 model 字段，保持其他内容不变。
// 直接替换顶层 model 字段，不反序列化整份历史和工具定义，保留未知字段与数字精度。
func redirectModelInBody(bodyBytes []byte, upstream *conversion.ConversionOptions) []byte {
	if len(bodyBytes) == 0 || !gjson.ValidBytes(bodyBytes) {
		return bodyBytes
	}
	root := gjson.ParseBytes(bodyBytes)
	if !root.IsObject() {
		return bodyBytes
	}
	modelVal := root.Get("model")
	if modelVal.Type != gjson.String {
		return bodyBytes
	}

	newModel := upstream.ResolveModel(modelVal.Str)
	if newModel == modelVal.Str {
		return bodyBytes // 模型未变，无需重编码
	}

	encodedModel, err := codec.MarshalJSONNoEscape(newModel)
	if err != nil {
		return bodyBytes
	}
	newBytes, err := sjson.SetRawBytes(bodyBytes, "model", encodedModel)
	if err != nil {
		return bodyBytes // 编码失败，返回原始数据
	}
	return newBytes
}

// BuildRequest 以显式输入构造 Claude 透传请求（不依赖 Gin）。
func (p *ClaudeProvider) buildRequest(input RequestInput, upstream *conversion.ConversionOptions, apiKey string) (*RequestOutcome, error) {
	bodyBytes := input.Body

	// 仅展开需改写的参数和缓存块，避免为整份历史创建对象树。
	// safeguards 等未知字段、数字精度与已有 tool_use.id 保持原样。
	if len(upstream.ModelMapping) > 0 || upstream.DefaultModel != "" {
		bodyBytes = redirectModelInBody(bodyBytes, upstream)
	}

	// 自动 Prompt Caching 断点注入：
	// 若现有断点 < 4，在 tools 末尾、system 末尾、最新消息与历史 anchor 自动补充 cache_control
	if !upstream.DisablePromptCacheInjection {
		injectedBytes, _, _ := prompt.InjectPromptCacheBreakpoints(bodyBytes)
		bodyBytes = injectedBytes
	}

	// 构建目标URL（"#"后缀与版本前缀约定见 upstreamreq.BuildUpstreamURL）
	endpoint := strings.TrimPrefix(input.Path, "/v1")
	targetURL := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", endpoint, upstream.UseFullURL)

	if input.RawQuery != "" {
		targetURL += "?" + input.RawQuery
	}

	// 先构造 URL 和请求头；请求体在所有改写完成后统一设置。
	req, err := http.NewRequestWithContext(input.Ctx, input.Method, targetURL, nil)
	if err != nil {
		return nil, err
	}

	// 使用统一的头部处理逻辑
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(input.Header, req.URL.Host)

	compatibility, identity := upstream.ResolveClientIdentity()
	upstreamreq.PrepareTargetIdentity(req.Header, "claude", compatibility, identity)
	if compatibility {
		upstreamreq.SeedDisguiseSession(req.Header, input.ConversationID, identity)
		if !gjson.ValidBytes(bodyBytes) {
			return nil, fmt.Errorf("解析请求体 stream 字段失败: 请求体不是有效 JSON")
		}
		streamField := gjson.GetBytes(bodyBytes, "stream")
		if streamField.Exists() && streamField.Type != gjson.True && streamField.Type != gjson.False && streamField.Type != gjson.Null {
			return nil, fmt.Errorf("解析请求体 stream 字段失败: stream 必须为布尔值")
		}
		bodyBytes = upstreamreq.ApplyDisguisedIdentity(
			req.Header,
			bodyBytes,
			identity,
			upstreamreq.BodyFormatMessages,
			streamField.Bool(),
		)
	}

	// 设置认证头（会覆盖客户端的认证头）
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)

	// Copilot 请求优化：如果上游为 Copilot / Github 兼容渠道，自动计算交互分类并附带 x-initiator / x-interaction-type 请求头
	hasBeta := req.Header.Get("anthropic-beta") != ""
	classification := prompt.ClassifyRequest(bodyBytes, hasBeta, true, true)
	prompt.ApplyCopilotHeaders(req.Header, classification)
	if mergedBody, ok := prompt.MergeToolResults(bodyBytes); ok {
		bodyBytes = mergedBody
	}

	// 首次发送与重试必须读取同一份最终载荷，不能捕获仍在改写的 bodyBytes。
	requestBody := bodyBytes
	if len(requestBody) > 0 {
		req.Body = io.NopCloser(bytes.NewReader(requestBody))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(requestBody)), nil
		}
	}
	req.ContentLength = int64(len(requestBody))
	req.Header.Del("Content-Length")

	return &RequestOutcome{Request: req, OriginalBody: bodyBytes}, nil
}

// ConvertToClaudeResponse 转换为 Claude 响应（直接透传）
func (p *ClaudeProvider) ConvertToClaudeResponse(providerResp *types.ProviderResponse) (*types.ClaudeResponse, error) {
	var claudeResp types.ClaudeResponse
	if err := json.Unmarshal(providerResp.Body, &claudeResp); err != nil {
		return nil, err
	}
	return &claudeResp, nil
}

// HandleStreamResponseCtx 处理流式响应（直接透传，支持客户端断连中止）
// 发送事件和读取正文都绑定 ctx，消费方退出后不会阻塞在 channel 或上游读取中。
func (p *ClaudeProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	pump := newStreamPump(ctx)
	eventChan, errChan := pump.eventChan, pump.errChan

	go func() {
		defer close(eventChan)
		defer close(errChan)
		defer codec.BindStreamBody(ctx, body)()

		scanner := pump.newScanner(body)
		for scanner.Scan() {
			event := scanner.Event()
			line, err := scanner.DataLine()
			if err != nil {
				pump.fail(err)
				return
			}
			payload, _ := codec.SSEDataJSON(line)
			var data struct {
				Type  string          `json:"type"`
				Error json.RawMessage `json:"error"`
			}
			if payload != "" {
				if err := json.Unmarshal([]byte(payload), &data); err != nil {
					pump.fail(err)
					return
				}
			}
			if event.Name == "error" || data.Type == "error" || (len(data.Error) > 0 && string(data.Error) != "null") {
				pump.fail(NewUpstreamStreamFailedError(proxycoreIsModelCapacity(payload), payload))
				return
			}
			// 下游安全与用量钩子共享单载荷事件；未知 JSON 字段保持原样。
			output, err := event.Normalized()
			if err != nil {
				pump.fail(err)
				return
			}
			if !pump.send(output) || data.Type == "message_stop" {
				return
			}
		}
		pump.finishRead(false, scanner.Err())
	}()

	return eventChan, errChan, nil
}
