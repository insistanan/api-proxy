package providers

import (
	"encoding/json"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/types"
)

// GeminiProvider Gemini 提供商
type GeminiProvider struct {
	streamInputTotal
	cacheLease                  *CacheLease
	shadowProviderID            string
	shadowSessionID             string
	shadowSnapshot              GeminiShadowSnapshot
	persistShadow               func(GeminiShadowTurn) error
	stripThoughtSignature       bool
	injectDummyThoughtSignature bool
}

// BuildRequest 以显式输入构造 Gemini 请求（不依赖 HTTP 框架）。
func (p *GeminiProvider) buildRequest(input RequestInput, upstream *conversion.ConversionOptions, apiKey string) (*RequestOutcome, error) {
	p.cacheLease = CacheLeaseFrom(input.Ctx)
	originalBodyBytes := input.Body
	if err := converters.ValidateClaudeConversion(input.Body, "gemini"); err != nil {
		return nil, err
	}

	var claudeReq types.ClaudeRequest
	if err := json.Unmarshal(originalBodyBytes, &claudeReq); err != nil {
		return nil, fmt.Errorf("解析Claude请求体失败: %w", err)
	}

	p.shadowProviderID = upstream.RequestIdentity(apiKey).Fingerprint() + "|" + upstream.ResolveModel(claudeReq.Model)
	p.shadowSessionID = input.ConversationID
	shadow, err := input.GeminiShadows.Get(input.Ctx, p.shadowProviderID, p.shadowSessionID)
	if err != nil {
		return nil, err
	}
	p.shadowSnapshot = shadow
	// Provider 随单次请求创建；闭包沿用该请求的取消信号和删除租约。
	providerID, sessionID, lease := p.shadowProviderID, p.shadowSessionID, p.cacheLease
	p.persistShadow = func(turn GeminiShadowTurn) error {
		var err error
		lease.Store(func() { err = input.GeminiShadows.Record(input.Ctx, providerID, sessionID, turn) })
		return err
	}
	p.stripThoughtSignature = upstream.StripThoughtSignature
	p.injectDummyThoughtSignature = upstream.InjectDummyThoughtSignature

	geminiReq, err := p.convertToGeminiRequest(&claudeReq, upstream)
	if err != nil {
		return nil, err
	}

	reqBodyBytes, err := json.Marshal(geminiReq)
	if err != nil {
		return nil, fmt.Errorf("序列化Gemini请求体失败: %w", err)
	}

	model := upstream.ResolveModel(claudeReq.Model)
	url := buildGeminiGenerateContentURL(upstream.GetEffectiveBaseURL(), model, claudeReq.Stream, upstream.UseFullURL)

	return buildMessagesConversionRequest(input, upstream, url, "gemini", reqBodyBytes, apiKey, claudeReq.Stream)
}

func buildGeminiGenerateContentURL(baseURL string, model string, stream bool, useFullURL ...bool) string {
	modelPath := strings.TrimPrefix(strings.TrimSpace(model), "/")
	if !strings.HasPrefix(modelPath, "models/") && !strings.HasPrefix(modelPath, "tunedModels/") {
		modelPath = "models/" + modelPath
	}

	action := "generateContent"
	if stream {
		action = "streamGenerateContent?alt=sse"
	}

	// "#"后缀与版本前缀约定见 upstreamreq.BuildUpstreamURL；Gemini 默认版本段为 /v1beta
	return upstreamreq.BuildUpstreamURL(baseURL, "/v1beta", fmt.Sprintf("/%s:%s", modelPath, action), useFullURL...)
}

// convertToGeminiRequest 转换为 Gemini 请求体
func (p *GeminiProvider) convertToGeminiRequest(claudeReq *types.ClaudeRequest, upstream *conversion.ConversionOptions) (map[string]interface{}, error) {
	systemText := buildGeminiSystemInstructionText(claudeReq)
	contents, err := p.convertMessages(claudeReq.Messages, p.shadowSnapshot)
	if err != nil {
		return nil, err
	}
	req := map[string]interface{}{
		"contents": contents,
	}

	// 添加系统指令
	if systemText != "" {
		req["systemInstruction"] = map[string]interface{}{
			"parts": []map[string]string{
				{"text": systemText},
			},
		}
	}

	// 生成配置
	genConfig := map[string]interface{}{}

	if claudeReq.MaxCompletionTokens > 0 {
		genConfig["maxOutputTokens"] = claudeReq.MaxCompletionTokens
	} else if claudeReq.MaxTokens > 0 {
		genConfig["maxOutputTokens"] = claudeReq.MaxTokens
	}

	if claudeReq.Temperature != nil {
		genConfig["temperature"] = *claudeReq.Temperature
	}
	if claudeReq.TopP != nil {
		genConfig["topP"] = *claudeReq.TopP
	}
	if claudeReq.TopK != nil {
		genConfig["topK"] = *claudeReq.TopK
	}
	if len(claudeReq.StopSequences) > 0 {
		genConfig["stopSequences"] = claudeReq.StopSequences
	}
	// output_config.format → responseMimeType + responseJsonSchema（请求校验已保证 schema 为对象）。
	if format, ok := claudeOutputFormatSchema(claudeReq.OutputConfig); ok {
		genConfig["responseMimeType"] = "application/json"
		genConfig["responseJsonSchema"] = format["schema"]
	}

	// thinking → generationConfig.thinkingConfig。Claude thinking 与 Responses
	// reasoning 同为 effort 语义，复用 converters.ResponsesReasoningToGeminiThinking
	// 的档位映射（Gemini 2.5 预算表 / Gemini 3 thinkingLevel 分支都在那里），
	// 不在 providers 再写一份。
	mappedRequest := *claudeReq
	mappedRequest.Model = upstream.ResolveModel(claudeReq.Model)
	if cfg, err := geminiThinkingConfigFromClaude(&mappedRequest); err != nil {
		return nil, err
	} else if cfg != nil {
		genConfig["thinkingConfig"] = cfg
	}

	if len(genConfig) > 0 {
		req["generationConfig"] = genConfig
	}

	// 工具
	var functionDeclarations []map[string]interface{}
	if len(claudeReq.Tools) > 0 {
		functionDeclarations = p.convertTools(claudeReq.Tools)
		if len(functionDeclarations) > 0 {
			req["tools"] = []map[string]interface{}{
				{
					"functionDeclarations": functionDeclarations,
				},
			}
		}
	}

	toolConfig, err := mapClaudeToolChoiceToGemini(claudeReq.ToolChoice)
	if err != nil {
		return nil, err
	}
	if toolConfig != nil && len(functionDeclarations) > 0 {
		req["toolConfig"] = toolConfig
	}

	return req, nil
}

// geminiThinkingConfigFromClaude 把 Claude thinking 配置转为 Gemini thinkingConfig。
// effort 解析复用 resolveClaudeReasoningEffort（与 Chat/Responses 上游同判据），
// 档位映射复用 converters.ResponsesReasoningToGeminiThinking。
func geminiThinkingConfigFromClaude(claudeReq *types.ClaudeRequest) (*types.GeminiThinkingConfig, error) {
	effort, err := resolveClaudeReasoningEffort(claudeReq)
	if err != nil {
		return nil, err
	}
	if effort == "" {
		return nil, nil
	}
	reasoning := map[string]interface{}{"effort": effort}
	return converters.ResponsesReasoningToGeminiThinking(claudeReq.Model, reasoning)
}

func buildGeminiSystemInstructionText(claudeReq *types.ClaudeRequest) string {
	parts := make([]string, 0, 1)
	if claudeReq.System != nil {
		if systemText := extractSystemText(claudeReq.System); systemText != "" {
			parts = append(parts, systemText)
		}
	}
	for _, msg := range claudeReq.Messages {
		if msg.Role != "system" {
			continue
		}
		if text := extractSystemText(msg.Content); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func mapClaudeToolChoiceToGemini(toolChoice interface{}) (map[string]interface{}, error) {
	if toolChoice == nil {
		return nil, nil
	}
	var choiceType, name, invalidLabel string
	switch value := toolChoice.(type) {
	case string:
		choiceType, invalidLabel = value, "字符串"
	case map[string]interface{}:
		choiceType, _ = value["type"].(string)
		invalidLabel = ".type"
		if choiceType == "tool" {
			name, _ = value["name"].(string)
			if name == "" {
				if tool, ok := value["tool"].(map[string]interface{}); ok {
					name, _ = tool["name"].(string)
				}
			}
			if name == "" {
				return nil, fmt.Errorf("Claude -> Gemini tool_choice.type=tool 缺少 name")
			}
		}
	default:
		return nil, fmt.Errorf("Claude -> Gemini 不支持的 tool_choice 类型: %T", toolChoice)
	}
	mode := ""
	switch choiceType {
	case "", "auto":
		mode = "AUTO"
	case "none":
		mode = "NONE"
	case "any":
		mode = "ANY"
	case "tool":
		if name != "" {
			mode = "ANY"
		}
	}
	if mode == "" {
		if invalidLabel == "字符串" {
			return nil, fmt.Errorf("Claude -> Gemini 不支持的 tool_choice 字符串: %s", choiceType)
		}
		return nil, fmt.Errorf("Claude -> Gemini 不支持的 tool_choice.type: %s", choiceType)
	}
	configuration := map[string]interface{}{"mode": mode}
	if name != "" {
		configuration["allowedFunctionNames"] = []string{name}
	}
	return map[string]interface{}{"functionCallingConfig": configuration}, nil
}

// convertTools 转换工具
func (p *GeminiProvider) convertTools(claudeTools []types.ClaudeTool) []map[string]interface{} {
	tools := []map[string]interface{}{}

	for _, tool := range claudeTools {
		if tool.Name == "" {
			continue
		}
		tools = append(tools, buildGeminiFunctionDeclaration(tool.Name, tool.Description, tool.InputSchema))
	}

	return tools
}

func buildGeminiFunctionDeclaration(name string, description string, inputSchema interface{}) map[string]interface{} {
	declaration := map[string]interface{}{
		"name":        name,
		"description": description,
	}

	declaration["parametersJsonSchema"] = inputSchema
	return declaration
}
