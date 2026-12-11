package converters

import (
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

// ConvertGeminiRequestToUpstream maps Gemini content to a non-native request.
func ConvertGeminiRequestToUpstream(input *types.GeminiRequest, model, target string, source conversion.ConversionSource) (map[string]interface{}, error) {
	switch target {
	case "claude", "openai", "responses":
	default:
		return nil, contract.Unsupported("不支持将 Gemini 请求转换到 %q", target)
	}
	if err := validateGeminiConversion(input, target); err != nil {
		return nil, err
	}
	request := map[string]interface{}{"model": model}
	cfg := input.GenerationConfig
	budget := 0
	if cfg != nil {
		budget = cfg.MaxOutputTokens
	}
	if target == "claude" {
		override, err := claudeOutputBudgetFromSource(source)
		if err != nil {
			return nil, err
		}
		if override > 0 {
			budget = override
		}
		budget, err = claudeOutputBudget(budget)
		if err != nil {
			return nil, err
		}
		request["max_tokens"] = budget
	}
	if err := putGeminiHistory(input, target, request); err != nil {
		return nil, err
	}
	if cfg != nil {
		if err := putGeminiGenerationConfig(cfg, target, model, budget, request); err != nil {
			return nil, err
		}
	}
	if tools := convertGeminiTools(input.Tools, target); len(tools) > 0 {
		request["tools"] = tools
	}
	if err := applyGeminiToolChoice(input, target, request); err != nil {
		return nil, err
	}
	return request, nil
}

func putGeminiHistory(input *types.GeminiRequest, target string, request map[string]interface{}) error {
	var system string
	if input.SystemInstruction != nil {
		system = extractTextFromGeminiParts(input.SystemInstruction.Parts)
	}
	if target == "responses" {
		if system != "" {
			request["instructions"] = system
		}
		history := make([]any, 0, len(input.Contents))
		err := writeGeminiHistory(input.Contents, target, func(item map[string]any) { history = append(history, item) })
		request["input"] = history
		return err
	}
	messages := make([]map[string]any, 0, len(input.Contents))
	if system != "" {
		if target == "claude" {
			request["system"] = system
		} else {
			messages = append(messages, map[string]any{"role": "system", "content": system})
		}
	}
	err := writeGeminiHistory(input.Contents, target, func(item map[string]any) { messages = append(messages, item) })
	request["messages"] = messages
	return err
}

func putGeminiGenerationConfig(cfg *types.GeminiGenerationConfig, target, model string, budget int, request map[string]interface{}) error {
	if target != "claude" && budget > 0 {
		field := "max_output_tokens"
		if target == "openai" {
			field = ChatOutputTokenLimitField(model)
		}
		request[field] = budget
	}
	if cfg.Temperature != nil {
		request["temperature"] = *cfg.Temperature
	}
	if cfg.TopP != nil {
		request["top_p"] = *cfg.TopP
	}
	stopField := "stop"
	if target == "claude" {
		stopField = "stop_sequences"
		if cfg.TopK != nil {
			request["top_k"] = *cfg.TopK
		}
	}
	if len(cfg.StopSequences) > 0 {
		request[stopField] = cfg.StopSequences
	}
	if cfg.ThinkingConfig != nil {
		reasoning, err := ExtractReasoningFromGemini(cfg.ThinkingConfig, budget)
		if err != nil {
			return err
		}
		switch target {
		case "claude":
			if reasoning.BudgetTokens > 0 && (reasoning.BudgetTokens < 1024 || reasoning.BudgetTokens >= budget) {
				return contract.Unsupported("Claude 思考预算必须至少 1024 且小于 max_tokens")
			}
			ApplyReasoningToClaude(reasoning, request, budget)
		case "openai":
			ApplyReasoningToOpenAIChat(reasoning, request)
		case "responses":
			ApplyReasoningToResponses(reasoning, request)
		}
	}
	format, err := parseGeminiStructuredOutput(cfg)
	if err != nil || format == nil {
		return err
	}
	switch target {
	case "claude":
		request["output_config"] = map[string]interface{}{"format": format.toClaudeOutputFormat()}
	case "openai":
		request["response_format"] = format.toChatResponseFormat()
	case "responses":
		request["text"] = format.toResponsesTextFormat()
	}
	return nil
}

func convertGeminiTools(tools []types.GeminiTool, target string) []map[string]interface{} {
	var result []map[string]interface{}
	for _, tool := range tools {
		for _, fn := range tool.FunctionDeclarations {
			schema := fn.JSONSchema()
			if schema == nil {
				schema = codec.EmptyToolParameters()
			}
			entry := map[string]interface{}{"name": fn.Name}
			if fn.Description != "" || target == "openai" {
				entry["description"] = fn.Description
			}
			switch target {
			case "claude":
				entry["input_schema"] = schema
			case "openai":
				entry["parameters"] = schema
				entry = map[string]interface{}{"type": "function", "function": entry}
			case "responses":
				entry["parameters"] = schema
				entry["type"] = "function"
			}
			result = append(result, entry)
		}
	}
	return result
}

// extractTextFromGeminiParts 从 Gemini Parts 中提取文本
func extractTextFromGeminiParts(parts []types.GeminiPart) string {
	texts := []string{}
	for _, part := range parts {
		if !part.Thought && part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}
