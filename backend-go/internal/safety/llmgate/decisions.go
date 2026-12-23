package llmgate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

// DecisionQuestion 描述单个具名选择题。决策结果作为 CallResult.Text 返回所选标签，
// 不要求决策模型生成聊天文本或自由形式的 JSON。
type DecisionQuestion struct {
	Name         string
	Instructions string
	Criteria     map[string]string
}

func buildDecisionRequestBody(model string, prompt Prompt) ([]byte, error) {
	question := prompt.Decision
	if question == nil || strings.TrimSpace(question.Name) == "" || strings.TrimSpace(question.Instructions) == "" || len(question.Criteria) < 2 {
		return nil, fmt.Errorf("决策调用需要具名问题、审核指令和至少两个选项")
	}
	if len(prompt.Messages) != 1 || prompt.Messages[0].Role != "user" {
		return nil, fmt.Errorf("决策调用只接受一个待审核的用户数据对象")
	}
	state := json.RawMessage(prompt.Messages[0].Content)
	if !json.Valid(state) {
		return nil, fmt.Errorf("决策输入不是有效的 JSON")
	}
	return codec.MarshalJSONNoEscape(map[string]any{
		"model": model,
		"state": state,
		"questions": map[string]any{question.Name: map[string]any{
			"type": "choice", "instructions": question.Instructions, "criteria": question.Criteria,
		}},
	})
}

func buildDecisionRequest(ctx context.Context, upstream *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
	if err := config.ValidateDecisionsUpstream(upstream); err != nil {
		return nil, err
	}
	url := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/decisions", upstream.UseFullURL)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("创建决策审批请求失败: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	upstreamreq.SetAuthenticationHeader(request.Header, apiKey)
	return request, nil
}

func decodeDecisionResponse(body []byte, question *DecisionQuestion) (*types.ClaudeResponse, error) {
	var envelope struct {
		Answers map[string]struct {
			Type   string `json:"type"`
			Choice string `json:"choice"`
		} `json:"answers"`
		Usage *types.Usage `json:"usage"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("解析决策响应失败: %w", err)
	}
	selected, found := envelope.Answers[question.Name]
	if !found {
		return nil, fmt.Errorf("决策响应缺少问题 %q 的答案", question.Name)
	}
	if _, ok := question.Criteria[selected.Choice]; selected.Type != "choice" || !ok {
		return nil, fmt.Errorf("决策响应的答案类型或选择值无效")
	}
	if envelope.Usage != nil {
		if envelope.Usage.InputTokens == 0 {
			envelope.Usage.InputTokens = envelope.Usage.PromptTokens
		}
		if envelope.Usage.OutputTokens == 0 {
			envelope.Usage.OutputTokens = envelope.Usage.CompletionTokens
		}
	}
	return &types.ClaudeResponse{
		Content: []types.ClaudeContent{{Type: "text", Text: selected.Choice}},
		Usage:   envelope.Usage,
	}, nil
}
