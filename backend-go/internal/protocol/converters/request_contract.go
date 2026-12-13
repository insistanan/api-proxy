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
	return validateSamplingAndBudgetRoot(gjson.ParseBytes(body), target)
}

func validateSamplingAndBudgetRoot(root gjson.Result, target string) error {
	var checkErr error
	root.ForEach(func(k, value gjson.Result) bool {
		switch k.String() {
		case "max_output_tokens", "max_tokens":
			if value.Type != gjson.Number || value.Float() <= 0 || value.Float() != math.Trunc(value.Float()) {
				checkErr = contract.Invalid("%s 必须是正整数", k.String())
				return false
			}
		case "temperature":
			if value.Type != gjson.Number || value.Float() < 0 || value.Float() > 2 {
				checkErr = contract.Invalid("temperature 必须在 0 到 2 之间")
				return false
			}
			if target == "claude" && value.Float() > 1 {
				checkErr = contract.Unsupported("Claude 无法接受 temperature > 1")
				return false
			}
		case "top_p":
			if value.Type != gjson.Number || value.Float() < 0 || value.Float() > 1 {
				checkErr = contract.Invalid("top_p 必须在 0 到 1 之间")
				return false
			}
		}
		return true
	})
	return checkErr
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
	params, err := options.ResolveExtraParams()
	if err != nil {
		return 0, err
	}
	var raw any
	found := false
	for _, item := range params {
		if item.Key == "max_tokens" {
			raw = item.Value
			found = true
			break
		}
	}
	if !found {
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
