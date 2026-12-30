package converters

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/types"
)

// 思考等级档位的统一内部表示：none/auto/minimal/low/medium/high/xhigh/max。
// 各协议入口解析后都必须归一化到该词汇表，再交给具体上游转换器渲染。
//
// 预算分界点（ReasoningBudgetTokens 与 EffortFromReasoningBudget 共用）：
//
//	minimal/low  -> 1024
//	medium/auto  -> 4096
//	high         -> 8192
//	xhigh/max    -> 16384
//
// 反向阈值取相邻预算的中点（2560/6144/12288），保证
// effort -> budget -> effort 的往返不发生档位漂移。
const (
	reasoningBudgetLow       = 1024
	reasoningBudgetMedium    = 4096
	reasoningBudgetHigh      = 8192
	reasoningBudgetXhigh     = 16384
	reasoningBudgetLowUpper  = 2560  // (< 2560 -> low)
	reasoningBudgetMedUpper  = 6144  // (< 6144 -> medium)
	reasoningBudgetHighUpper = 12288 // (< 12288 -> high)，>= 12288 -> xhigh
)

// NormalizeReasoningEffortForConstrainedUpstream 将外部等级映射为内部标准档位。
// 修复：保留 "max" 作为一个合法档位，因为部分国产模型或兼容网关（如硅基流动）
// 的 OpenAPI 兼容层自己扩展了 "max" 值。强行折叠为 "xhigh" 会导致上游不识别。
func NormalizeReasoningEffortForConstrainedUpstream(effort string) (string, error) {
	switch effort {
	case "", "none", "auto", "minimal", "low", "medium", "high", "xhigh", "max":
		return effort, nil
	case "ultra":
		return "max", nil
	default:
		return "", fmt.Errorf("不支持的 reasoning.effort=%q", effort)
	}
}

// ReasoningBudgetTokens 把 effort 映射为 Claude thinking.budget_tokens。
// maxOutputTokens <= 0 时使用档位默认预算；> 0 时按比例分配，并确保 budget < maxOutputTokens。
//
// high 与 xhigh/max 使用不同比例（0.8 / 0.9），保证 Responses->Claude 路径下二者可区分。
func ReasoningBudgetTokens(effort string, maxOutputTokens int) int {
	if maxOutputTokens <= 0 {
		switch effort {
		case "minimal", "low":
			return reasoningBudgetLow
		case "medium", "auto":
			return reasoningBudgetMedium
		case "high":
			return reasoningBudgetHigh
		case "xhigh", "max":
			return reasoningBudgetXhigh
		default:
			return 0
		}
	}
	ratio := 0.5
	switch effort {
	case "minimal", "low":
		ratio = 0.25
	case "medium", "auto":
		ratio = 0.5
	case "high":
		ratio = 0.8
	case "xhigh", "max":
		// 预留约 10% 输出，其余给思考，区分 max 与 high。
		ratio = 0.9
	default:
		return 0
	}
	budget := int(float64(maxOutputTokens) * ratio)
	if budget < reasoningBudgetLow {
		budget = reasoningBudgetLow
	}
	if budget >= maxOutputTokens {
		budget = maxOutputTokens - 1
	}
	if budget <= 0 {
		return 0
	}
	return budget
}

// EffortFromReasoningBudget 把 Claude thinking.budget_tokens（或 Gemini thinkingBudget 数值）
// 反向归一化为内部 effort 档位。阈值与 ReasoningBudgetTokens 的默认预算表对齐，
// 保证 mirror 路径不降级。budget <= 0 视为自适应（auto）。
func EffortFromReasoningBudget(budget int) string {
	switch {
	case budget <= 0:
		return "auto"
	case budget < reasoningBudgetLowUpper:
		return "low"
	case budget < reasoningBudgetMedUpper:
		return "medium"
	case budget < reasoningBudgetHighUpper:
		return "high"
	default:
		return "xhigh"
	}
}

// HasHighReasoningEffort 只看最终上游协议的请求级控制字段。无法确定档位时不改变发送策略。
func HasHighReasoningEffort(service string, body []byte) bool {
	var effort string
	switch service {
	case "responses":
		effort = gjson.GetBytes(body, "reasoning.effort").Str
	case "openai":
		effort = gjson.GetBytes(body, "reasoning_effort").Str
	case "claude":
		// 不解码消息、工具或 output_config.format 中的完整 schema。
		var req types.ClaudeRequest
		if raw := gjson.GetBytes(body, "output_config.effort"); raw.Exists() {
			if raw.Type != gjson.String {
				return false
			}
			req.OutputConfig = map[string]any{"effort": raw.Str}
		}
		if thinking := gjson.GetBytes(body, "thinking"); thinking.Exists() {
			if !thinking.IsObject() || json.Unmarshal([]byte(thinking.Raw), &req.Thinking) != nil {
				return false
			}
			req.MaxTokens = int(gjson.GetBytes(body, "max_tokens").Int())
		}
		cfg, err := ExtractReasoningFromClaude(&req)
		if err != nil {
			return false
		}
		effort = cfg.Effort
	case "gemini":
		raw := gjson.GetBytes(body, "generationConfig.thinkingConfig")
		var cfg types.GeminiThinkingConfig
		if !raw.IsObject() || json.Unmarshal([]byte(raw.Raw), &cfg) != nil {
			return false
		}
		// 渠道覆盖可直接发出 xhigh/max；入口转换器只接受原生 level。
		if level := strings.ToLower(strings.TrimSpace(cfg.ThinkingLevel)); level == "xhigh" || level == "max" {
			return true
		}
		level, err := EffortFromGeminiThinkingConfig(&cfg)
		if err != nil {
			return false
		}
		effort = level
	}
	return effort == "high" || effort == "xhigh" || effort == "max"
}

// ReasoningEffortToOpenAIChatReasoningEffort 把内部 effort 映射为 OpenAI Chat
// reasoning_effort 字段值。返回空串表示应省略该字段（auto / 无思考）。
func ReasoningEffortToOpenAIChatReasoningEffort(effort string) string {
	switch effort {
	case "", "auto":
		return ""
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return effort
	default:
		return ""
	}
}

// EffortFromGeminiThinkingConfig 把 Gemini 入口请求的 thinkingConfig 解析为内部 effort。
// 优先级：thinkingLevel > thinkingBudget > includeThoughts。返回空串表示未配置思考参数。
//
// thinkingLevel: none/minimal/low/medium/high（minimal 视为 low，none 表示关闭思考）。
// thinkingBudget: 0 表示关闭思考；-1 表示自适应；正值走 EffortFromReasoningBudget 反向阈值。
// includeThoughts=true 且无 level/budget：视为 auto（自适应）。
func EffortFromGeminiThinkingConfig(cfg *types.GeminiThinkingConfig) (string, error) {
	if cfg == nil {
		return "", nil
	}
	if level := strings.ToLower(strings.TrimSpace(cfg.ThinkingLevel)); level != "" {
		switch level {
		case "none":
			return "none", nil
		case "minimal":
			return "minimal", nil
		case "low", "medium", "high":
			return level, nil
		default:
			return "", fmt.Errorf("thinkingLevel 无效: %q", level)
		}
	}
	if cfg.ThinkingBudget != nil {
		budget := int(*cfg.ThinkingBudget)
		switch {
		case budget == 0:
			return "none", nil
		case budget == -1:
			return "auto", nil
		default:
			if budget < 0 {
				return "", fmt.Errorf("thinkingBudget 只能为 -1、0 或正整数")
			}
			return EffortFromReasoningBudget(budget), nil
		}
	}
	if cfg.IncludeThoughts {
		return "auto", nil
	}
	return "", nil
}
