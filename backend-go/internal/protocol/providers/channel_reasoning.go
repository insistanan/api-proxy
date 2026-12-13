package providers

import (
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/conversion"
	"io"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
)

type requestBuildFunc func(RequestInput, *conversion.ConversionOptions, string) (*RequestOutcome, error)

func buildWithChannelReasoning(input RequestInput, source conversion.ConversionSource, apiKey string, build requestBuildFunc) (*RequestOutcome, error) {
	upstream := conversion.ConversionOptionsOf(source)
	if upstream == nil || upstream.ResolveModel == nil || upstream.Identity == nil {
		return nil, &conversion.OptionsError{Message: "协议构建缺少渠道转换选项、模型解析器或上游身份解析器"}
	}
	overrideReasoning := converters.HasChannelReasoningOverride(upstream)
	if !overrideReasoning && len(upstream.ExtraParams) == 0 {
		return build(input, upstream, apiKey)
	}
	var err error
	if overrideReasoning {
		if err := conversion.ValidateConversionReasoning(upstream); err != nil {
			return nil, err
		}
		input.Body, err = converters.RemoveRequestReasoningParameters(input.Body)
		if err != nil {
			return nil, err
		}
	}
	buildUpstream := upstream
	if overrideReasoning && upstream.ReasoningEffort == "none" && upstream.RequireReasoningContent {
		// 此能力是在思考模式下探测到的；强制关闭后不应要求客户端补旧推理原文。
		// 仍保留已有原文与其他历史归属保护，不伪造缺失内容。
		upstreamCopy := *upstream
		upstreamCopy.RequireReasoningContent = false
		buildUpstream = &upstreamCopy
	}
	outcome, err := build(input, buildUpstream, apiKey)
	if err != nil {
		return outcome, err
	}
	if outcome == nil || outcome.Request == nil || outcome.Request.GetBody == nil {
		return outcome, fmt.Errorf("渠道请求体覆盖需要可重放的上游请求体")
	}
	var body []byte
	if immBody, ok := upstreamreq.BodyImmutableBytes(outcome.Request.Body); ok {
		body = immBody
	} else {
		replay, err := outcome.Request.GetBody()
		if err != nil {
			return outcome, fmt.Errorf("读取上游请求副本失败: %w", err)
		}
		readBody, readErr := io.ReadAll(replay)
		if err := errors.Join(readErr, replay.Close()); err != nil {
			return outcome, fmt.Errorf("读取上游请求副本失败: %w", err)
		}
		body = readBody
	}
	model := ""
	if overrideReasoning {
		model = upstream.ResolveModel(gjson.GetBytes(input.Body, "model").String())
	}
	controlled, err := converters.ApplyChannelRequestOverrides(body, upstream, model)
	if err != nil {
		return outcome, err
	}
	if err := outcome.Request.Body.Close(); err != nil {
		return outcome, fmt.Errorf("关闭原上游请求体失败: %w", err)
	}
	upstreamreq.SetReplayableBody(outcome.Request, controlled)
	outcome.Request.TransferEncoding = nil
	outcome.Request.Header.Set("Content-Type", "application/json")
	return outcome, nil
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
