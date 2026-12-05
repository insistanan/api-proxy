package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
	"io"
	"log"
	"net/http"
	"strings"
)

// MessagesResponsesProvider 将 Claude Messages 入口请求转换为 OpenAI Responses 上游协议。
// 字段仅在单次请求生命周期内使用（handler 内同一实例会串联 Convert/Stream）。
type MessagesResponsesProvider struct {
	streamInputTotal
	chainStore     ResponseChains
	cacheLease     *CacheLease
	conversationID string
	claudeReq      *types.ClaudeRequest
	upstream       *conversion.ConversionOptions
	resolvedModel  string
	enableChain    bool
	chainIdentity  upstreamcontrol.Identity
}

type claudeResponsesRequest struct {
	Model                string        `json:"model"`
	Instructions         string        `json:"instructions,omitempty"`
	Input                []interface{} `json:"input"`
	Stream               bool          `json:"stream"`
	MaxOutputTokens      int           `json:"max_output_tokens,omitempty"`
	Temperature          *float64      `json:"temperature,omitempty"`
	TopP                 *float64      `json:"top_p,omitempty"`
	Stop                 []string      `json:"stop,omitempty"`
	Tools                []interface{} `json:"tools,omitempty"`
	ToolChoice           interface{}   `json:"tool_choice,omitempty"`
	ParallelToolCalls    *bool         `json:"parallel_tool_calls,omitempty"`
	Text                 interface{}   `json:"text,omitempty"`
	Reasoning            interface{}   `json:"reasoning,omitempty"`
	PromptCacheKey       string        `json:"prompt_cache_key,omitempty"`
	PromptCacheRetention string        `json:"prompt_cache_retention,omitempty"`
	PreviousResponseID   string        `json:"previous_response_id,omitempty"`
}

// BuildRequest 以显式输入构造 Responses 上游请求（不依赖 Gin）。
func (p *MessagesResponsesProvider) buildRequest(input RequestInput, upstream *conversion.ConversionOptions, apiKey string) (*RequestOutcome, error) {
	originalBodyBytes := input.Body
	if err := converters.ValidateClaudeConversion(input.Body, "responses"); err != nil {
		return nil, err
	}

	var claudeReq types.ClaudeRequest
	if err := json.Unmarshal(originalBodyBytes, &claudeReq); err != nil {
		return nil, fmt.Errorf("解析Claude请求体失败: %w", err)
	}

	p.cacheLease = CacheLeaseFrom(input.Ctx)
	p.chainStore = input.Chains
	// 链缓存与删除共用内部会话 ID；不自行从客户端字段猜测第二套身份。
	conversationID := strings.TrimSpace(input.ConversationID)
	p.conversationID = conversationID
	p.claudeReq = &claudeReq
	p.upstream = upstream
	p.resolvedModel = upstream.ResolveModel(claudeReq.Model)
	p.enableChain = upstream.EnablePreviousResponseID && conversationID != ""
	p.chainIdentity = upstream.RequestIdentity(apiKey)
	responsesReq, err := claudeRequestToResponsesRequest(&claudeReq, upstream, conversationID, p.chainIdentity, p.chainStore)
	if err != nil {
		return nil, err
	}
	reqBodyBytes, err := codec.MarshalJSONNoEscape(responsesReq)
	if err != nil {
		return nil, fmt.Errorf("序列化Responses请求体失败: %w", err)
	}

	req, err := http.NewRequestWithContext(input.Ctx, http.MethodPost, upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/responses", upstream.UseFullURL), bytes.NewReader(reqBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("创建Responses请求失败: %w", err)
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(input.Header, req.URL.Host)
	compatibility, identity := upstream.ResolveClientIdentity()
	upstreamreq.PrepareTargetIdentity(req.Header, "responses", compatibility, identity)
	if compatibility {
		upstreamreq.SeedDisguiseSession(req.Header, conversationID, identity)
		reqBodyBytes = upstreamreq.ApplyDisguisedIdentity(
			req.Header,
			reqBodyBytes,
			identity,
			upstreamreq.BodyFormatResponses,
			claudeReq.Stream,
		)
		req.Body = io.NopCloser(bytes.NewReader(reqBodyBytes))
		req.ContentLength = int64(len(reqBodyBytes))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(reqBodyBytes)), nil }
		req.Header.Del("Content-Length")
	}
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	req.Header.Set("Content-Type", "application/json")

	return &RequestOutcome{Request: req, OriginalBody: originalBodyBytes}, nil
}

func (p *MessagesResponsesProvider) ConvertToClaudeResponse(providerResp *types.ProviderResponse) (*types.ClaudeResponse, error) {
	var responsesResp types.ResponsesResponse
	if err := json.Unmarshal(providerResp.Body, &responsesResp); err != nil {
		return nil, err
	}
	if p.enableChain && p.claudeReq != nil {
		p.cacheLease.Store(func() {
			rememberResponsesChainFromBody(p.conversationID, p.claudeReq, p.upstream, p.resolvedModel, providerResp.Body, p.chainIdentity, p.chainStore)
		})
	}
	return responsesResponseToClaude(&responsesResp)
}

func (p *MessagesResponsesProvider) HandleStreamResponseCtx(ctx context.Context, body io.ReadCloser) (<-chan string, <-chan error, error) {
	pump := newStreamPump(ctx)
	eventChan, errChan := pump.eventChan, pump.errChan

	conversationID := p.conversationID
	claudeReq := p.claudeReq
	upstream := p.upstream
	resolvedModel := p.resolvedModel
	enableChain := p.enableChain
	chainIdentity := p.chainIdentity
	chains := p.chainStore

	go func() {
		defer close(eventChan)
		defer close(errChan)
		defer codec.BindStreamBody(ctx, body)()

		send := pump.send
		fail := pump.fail

		state := newResponsesToClaudeStreamState()
		scanner := pump.newScanner(body)

		for scanner.Scan() {
			select {
			case <-ctx.Done():
				return
			default:
			}
			line, err := scanner.DataLine()
			if err != nil {
				fail(err)
				return
			}
			if payload, isData := codec.ParseSSEDataLine(line); isData && payload == codec.SSEDoneMarker {
				break
			}
			if line == "" {
				continue
			}
			events := state.processLine(line)
			// 先登记总量再发事件，消费端处理 message_delta 时已能读到同一轮的值。
			p.store(state.inputTotalTokens)
			for _, event := range events {
				if !send(event) {
					return
				}
			}
			if state.completed || state.failed {
				break
			}
		}
		// 流内失败（response.failed / 顶层 error）：经 errChan 上报由消费端统一
		// 写错误事件并补终止序列；不伪造 message_stop，也不登记链/缓存。
		if state.failed {
			fail(NewUpstreamStreamFailedError(state.capacityError, state.failedMessage))
			return
		}
		if !pump.finishRead(state.completed, scanner.Err()) {
			return
		}
		for _, event := range state.finish() {
			if !send(event) {
				return
			}
		}

		if enableChain && chains != nil && state.completed && claudeReq != nil && state.upstreamResponseID != "" {
			p.cacheLease.Store(func() {
				fingerprint, err := state.outputFingerprint()
				if err == nil {
					err = rememberResponsesChain(conversationID, claudeReq, upstream, resolvedModel,
						state.upstreamResponseID, fingerprint, chainIdentity, chains)
				}
				if err != nil {
					chains.Clear(conversationID)
					log.Printf("[ResponsesChain] 登记会话链失败，已清链: %v", err)
				}
			})
		}
	}()

	return eventChan, errChan, nil
}
