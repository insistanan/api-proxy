package providers

import (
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

	input.ConversationID = conversationID
	return buildMessagesConversionRequest(input, upstream, upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/responses", upstream.UseFullURL), "responses", reqBodyBytes, apiKey, claudeReq.Stream)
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
	conversationID, claudeReq := p.conversationID, p.claudeReq
	upstream, resolvedModel := p.upstream, p.resolvedModel
	enableChain, chainIdentity, chains := p.enableChain, p.chainIdentity, p.chainStore
	return startStream(ctx, body, func(pump *streamPump, scanner *codec.SSEEventReader) {
		state := newResponsesToClaudeStreamState()
		if !pump.read(scanner, func(_ codec.SSEEvent, line string) streamStep {
			if ctx.Err() != nil {
				return streamDone
			}
			if line == codec.SSEDataLinePrefix+codec.SSEDoneMarker {
				return streamFinish
			}
			if line == "" {
				return streamNext
			}
			events := state.processLine(line)
			p.store(state.inputTotalTokens)
			if !pump.sendAll(events) {
				return streamDone
			}
			if state.completed || state.failed {
				return streamFinish
			}
			return streamNext
		}) {
			return
		}
		if state.failed {
			pump.fail(NewUpstreamStreamFailedError(state.capacityError, state.failedMessage))
			return
		}
		if !pump.finishRead(state.completed, scanner.Err()) || !pump.sendAll(state.finish()) {
			return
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
	})
}
