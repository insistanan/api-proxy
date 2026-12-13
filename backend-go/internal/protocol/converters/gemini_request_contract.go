package converters

import (
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

func validateGeminiConversion(req *types.GeminiRequest, target string) error {
	var rawRoot gjson.Result
	var genCfgRaw, toolCfgRaw, toolsRaw, contentsRaw gjson.Result
	if len(req.RawJSON) > 0 {
		rawRoot = gjson.ParseBytes(req.RawJSON)
		rawRoot.ForEach(func(k, v gjson.Result) bool {
			switch k.String() {
			case "generationConfig":
				genCfgRaw = v
			case "toolConfig":
				toolCfgRaw = v
			case "tools":
				toolsRaw = v
			case "contents":
				contentsRaw = v
			}
			return true
		})
	}
	if genCfgRaw.IsObject() {
		if value := genCfgRaw.Get("maxOutputTokens"); value.Exists() && value.Int() <= 0 {
			return contract.Invalid("generationConfig.maxOutputTokens 必须为正整数")
		}
		if value := genCfgRaw.Get("candidateCount"); value.Exists() && value.Int() <= 0 {
			return contract.Invalid("generationConfig.candidateCount 必须为正整数")
		}
	}
	if len(req.SafetySettings) > 0 {
		return contract.Unsupported("Gemini → %s 无法等价映射 safetySettings", target)
	}
	if req.CachedContent != "" {
		return contract.Unsupported("cachedContent 只能由原生 Gemini 上游处理")
	}
	if cfg := req.GenerationConfig; cfg != nil {
		if cfg.Temperature != nil {
			if *cfg.Temperature < 0 || *cfg.Temperature > 2 {
				return contract.Invalid("temperature 必须在 0 到 2 之间")
			}
			if target == "claude" && *cfg.Temperature > 1 {
				return contract.Unsupported("Claude 无法接受 temperature > 1")
			}
		}
		if cfg.TopP != nil && (*cfg.TopP < 0 || *cfg.TopP > 1) {
			return contract.Invalid("topP 必须在 0 到 1 之间")
		}
		if (target == "openai" || target == "responses") && cfg.TopK != nil {
			return contract.Unsupported("%s 无法等价表达 Gemini topK", target)
		}
		if cfg.CandidateCount < 0 {
			return contract.Invalid("candidateCount 必须为正整数")
		}
		if cfg.CandidateCount > 1 {
			return contract.Unsupported("Gemini → %s 当前只支持一个候选", target)
		}
		if len(cfg.ResponseModalities) > 0 {
			return contract.Unsupported("Gemini → %s 尚不支持指定输出模态", target)
		}
		if format, err := parseGeminiStructuredOutput(cfg); err != nil {
			return err
		} else if format != nil && target == "claude" {
			if err := format.requireSchema("Gemini", target); err != nil {
				return err
			}
		}
		if cfg.MaxOutputTokens < 0 {
			return contract.Invalid("maxOutputTokens 必须为正数")
		}
		if cfg.ThinkingConfig != nil {
			thinking := cfg.ThinkingConfig
			if thinking.ThinkingBudget != nil && *thinking.ThinkingBudget < -1 {
				return contract.Invalid("thinkingBudget 只能为 -1、0 或正整数")
			}
			switch thinking.ThinkingLevel {
			case "", "none", "minimal", "low", "medium", "high":
			default:
				return contract.Invalid("thinkingLevel 无效: %q", thinking.ThinkingLevel)
			}
		}
	}
	if req.SystemInstruction != nil {
		for _, part := range req.SystemInstruction.Parts {
			if part.InlineData != nil || part.FileData != nil || part.FunctionCall != nil || part.FunctionResponse != nil {
				return contract.Unsupported("Gemini 系统指令只能转换文本")
			}
		}
	}
	if genCfgRaw.IsObject() {
		var cfgErr error
		genCfgRaw.ForEach(func(k, _ gjson.Result) bool {
			switch k.String() {
			case "audioTimestamp", "speechConfig", "mediaResolution", "responseLogprobs", "logprobs":
				cfgErr = contract.Unsupported("Gemini → %s 尚不支持 generationConfig.%s", target, k.String())
				return false
			}
			return true
		})
		if cfgErr != nil {
			return cfgErr
		}
	}
	if toolCfgRaw.IsObject() && toolCfgRaw.Get("retrievalConfig").Exists() {
		return contract.Unsupported("Gemini → %s 尚不支持 toolConfig.retrievalConfig", target)
	}
	if toolsRaw.IsArray() {
		var toolErr error
		toolsRaw.ForEach(func(_, tool gjson.Result) bool {
			tool.ForEach(func(k, _ gjson.Result) bool {
				if field := k.String(); field != "functionDeclarations" {
					toolErr = contract.Unsupported("Gemini → %s 不支持工具 %q", target, field)
					return false
				}
				return true
			})
			return toolErr == nil
		})
		if toolErr != nil {
			return toolErr
		}
	}
	if contentsRaw.IsArray() {
		if err := validateGeminiRawContents(contentsRaw, target); err != nil {
			return err
		}
	}
	return nil
}

func validateGeminiRawContents(contentsRaw gjson.Result, target string) error {
	var contentErr error
	contentsRaw.ForEach(func(_, content gjson.Result) bool {
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			part.ForEach(func(k, v gjson.Result) bool {
				switch field := k.String(); field {
				case "text", "thought", "thoughtSignature", "thought_signature", "inlineData", "fileData":
				case "functionCall":
					if v.Get("partialArgs").Exists() {
						contentErr = contract.Unsupported("Gemini → %s 尚不支持 functionCall.partialArgs", target)
						return false
					}
					if v.Get("willContinue").Exists() {
						contentErr = contract.Unsupported("Gemini → %s 尚不支持 functionCall.willContinue", target)
						return false
					}
				case "functionResponse":
					if v.Get("parts").Exists() {
						contentErr = contract.Unsupported("Gemini → %s 尚不支持 functionResponse.parts", target)
						return false
					}
					if v.Get("scheduling").Exists() {
						contentErr = contract.Unsupported("Gemini → %s 尚不支持 functionResponse.scheduling", target)
						return false
					}
					if v.Get("willContinue").Exists() {
						contentErr = contract.Unsupported("Gemini → %s 尚不支持 functionResponse.willContinue", target)
						return false
					}
				default:
					contentErr = contract.Unsupported("Gemini → %s 不支持 part 字段 %q", target, field)
					return false
				}
				return true
			})
			return contentErr == nil
		})
		return contentErr == nil
	})
	return contentErr
}

func applyGeminiToolChoice(req *types.GeminiRequest, target string, payload map[string]interface{}) error {
	if req.ToolConfig == nil || req.ToolConfig.FunctionCallingConfig == nil {
		return nil
	}
	cfg := req.ToolConfig.FunctionCallingConfig
	choice := "auto"
	switch cfg.Mode {
	case "", "AUTO":
	case "NONE":
		choice = "none"
	case "ANY":
		choice = "required"
	default:
		return contract.Unsupported("Gemini → %s 不支持工具模式 %q", target, cfg.Mode)
	}
	if len(cfg.AllowedFunctionNames) > 1 || (len(cfg.AllowedFunctionNames) > 0 && cfg.Mode != "ANY") {
		return contract.Unsupported("Gemini → %s 无法等价表达 allowedFunctionNames", target)
	}
	if len(cfg.AllowedFunctionNames) == 1 {
		name := cfg.AllowedFunctionNames[0]
		if target == "claude" {
			payload["tool_choice"] = map[string]interface{}{"type": "tool", "name": name}
		} else if target == "responses" {
			payload["tool_choice"] = map[string]interface{}{"type": "function", "name": name}
		} else {
			payload["tool_choice"] = map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": name}}
		}
	} else if target == "claude" {
		if choice == "required" {
			choice = "any"
		}
		payload["tool_choice"] = map[string]interface{}{"type": choice}
	} else {
		payload["tool_choice"] = choice
	}
	names := make(map[string]bool)
	for _, tool := range req.Tools {
		for _, declaration := range tool.FunctionDeclarations {
			names[declaration.Name] = true
		}
	}
	return contract.ToolChoice(payload["tool_choice"], names)
}
