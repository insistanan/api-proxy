package converters

import (
	"encoding/json"
	"math"
	"strconv"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/contract"
)

func validateSamplingAndBudget(body []byte, target string) error {
	for _, field := range []string{"max_output_tokens", "max_tokens"} {
		value := gjson.GetBytes(body, field)
		if value.Exists() && (value.Type != gjson.Number || value.Float() <= 0 || value.Float() != math.Trunc(value.Float())) {
			return contract.Invalid("%s 必须是正整数", field)
		}
	}
	for field, maximum := range map[string]float64{"temperature": 2, "top_p": 1} {
		value := gjson.GetBytes(body, field)
		if !value.Exists() {
			continue
		}
		if value.Type != gjson.Number || value.Float() < 0 || value.Float() > maximum {
			return contract.Invalid("%s 必须在 0 到 %v 之间", field, maximum)
		}
		if field == "temperature" && target == "claude" && value.Float() > 1 {
			return contract.Unsupported("Claude 无法接受 temperature > 1")
		}
	}
	return nil
}

const defaultClaudeOutputBudget = 65536

// claudeOutputBudgetFromSource 读取渠道对最终 Claude max_tokens 的显式覆盖。
// extraParams 在协议转换后才整体写入请求体，因此预算必须提前参与转换，才能让思考预算
// 与最终输出上限保持一致。
func claudeOutputBudgetFromSource(source conversion.ConversionSource) (int, error) {
	options := conversion.ConversionOptionsOf(source)
	if options == nil || len(options.ExtraParams) == 0 {
		return 0, nil
	}
	params, err := conversion.ParseExtraParams(options.ExtraParams)
	if err != nil {
		return 0, err
	}
	raw, ok := params["max_tokens"]
	if !ok {
		return 0, nil
	}
	number, ok := raw.(json.Number)
	if !ok {
		return 0, &conversion.OptionsError{Message: "渠道 max_tokens 必须是正整数"}
	}
	if budget, err := strconv.ParseInt(number.String(), 10, strconv.IntSize); err == nil && budget > 0 {
		return int(budget), nil
	}
	value, err := number.Float64()
	budget, valid := numericBudgetTokens(value)
	if err != nil || !valid || budget <= 0 {
		return 0, &conversion.OptionsError{Message: "渠道 max_tokens 必须是正整数"}
	}
	return budget, nil
}

// claudeOutputBudget 统一源协议缺省预算的处理。Claude Messages 要求该字段，
// 缺少时沿用历史兼容默认值；客户端或渠道显式值仍优先于默认值。
func claudeOutputBudget(explicit int) (int, error) {
	if explicit > 0 {
		return explicit, nil
	}
	if explicit < 0 {
		return 0, contract.Invalid("输出 token 上限必须为正整数")
	}
	return defaultClaudeOutputBudget, nil
}
