package providers

import (
	"fmt"
	"net/http"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
)

type requestBuildFunc func(RequestInput, *conversion.ConversionOptions, string) (*RequestOutcome, error)

func buildWithChannelReasoning(input RequestInput, source conversion.ConversionSource, apiKey string, build requestBuildFunc) (*RequestOutcome, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if upstream == nil || upstream.ResolveModel == nil || upstream.Identity == nil {
		return nil, &conversion.OptionsError{Message: "协议构建缺少渠道转换选项、模型解析器或上游身份解析器"}
	}
	if !converters.HasChannelReasoningOverride(upstream) {
		return build(input, upstream, apiKey)
	}
	if err := conversion.ValidateConversionReasoning(upstream); err != nil {
		return nil, err
	}
	body, err := converters.RemoveRequestReasoningParameters(input.Body)
	if err != nil {
		return nil, err
	}
	// 渠道覆盖发生在入口校验之后，旧信封仍含客户端的思考参数。
	input.Body = body
	input.ClaudeRequest = nil
	input.ResponsesEnvelope = nil
	if upstream.ReasoningEffort == "none" && upstream.RequireReasoningContent {
		// 关闭思考后不要求客户端补旧推理原文，仍保留已有原文与历史归属保护。
		upstreamCopy := *upstream
		upstreamCopy.RequireReasoningContent = false
		upstream = &upstreamCopy
	}
	return build(input, upstream, apiKey)
}

// 渠道参数可以覆盖 instructions 或设置 cachedContent，Antigravity 必须读取最终值。
// 在首次绑定正文前完成改写，避免重新打开请求副本。
func finalizeProviderBody(req *http.Request, input RequestInput, upstream *conversion.ConversionOptions, body []byte, protocol string, stream bool) error {
	overrideReasoning := converters.HasChannelReasoningOverride(upstream)
	var err error
	if overrideReasoning || len(upstream.ExtraParams) != 0 {
		if len(body) == 0 {
			return fmt.Errorf("渠道请求体覆盖需要可重放的上游请求体")
		}
		model := ""
		if overrideReasoning {
			model = upstream.ResolveModel(gjson.GetBytes(input.Body, "model").String())
		}
		body, err = converters.ApplyChannelRequestOverrides(body, upstream, model)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
	}
	if enabled, identity := upstream.ResolveClientIdentity(); enabled && identity == upstreamreq.IdentityKindAntigravity {
		body, err = upstreamreq.ApplyDisguisedIdentity(req, body, identity, upstreamreq.BodyFormatForServiceType(protocol), stream)
		if err != nil {
			return err
		}
	}
	if len(body) > 0 {
		upstreamreq.SetReplayableBody(req, body)
	} else {
		req.Header.Del("Content-Length")
	}
	return nil
}

// 保持各 Provider 的状态与成功处理实例一致，只包装请求级参数。
func (p *ClaudeProvider) BuildRequest(input RequestInput, source conversion.ConversionSource, apiKey string) (*RequestOutcome, error) {
	return buildWithChannelReasoning(input, source, apiKey, p.buildRequest)
}

func (p *OpenAIProvider) BuildRequest(input RequestInput, source conversion.ConversionSource, apiKey string) (*RequestOutcome, error) {
	return buildWithChannelReasoning(input, source, apiKey, p.buildRequest)
}

func (p *GeminiProvider) BuildRequest(input RequestInput, source conversion.ConversionSource, apiKey string) (*RequestOutcome, error) {
	return buildWithChannelReasoning(input, source, apiKey, p.buildRequest)
}

func (p *MessagesResponsesProvider) BuildRequest(input RequestInput, source conversion.ConversionSource, apiKey string) (*RequestOutcome, error) {
	return buildWithChannelReasoning(input, source, apiKey, p.buildRequest)
}

func (p *ResponsesProvider) BuildRequest(input RequestInput, source conversion.ConversionSource, apiKey string) (*RequestOutcome, error) {
	return buildWithChannelReasoning(input, source, apiKey, p.buildRequest)
}
