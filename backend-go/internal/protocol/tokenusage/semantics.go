// 三家协议 usage 语义归一。
//
// 同一判据此前在 converters / providers / api 各入口分别实现，注释互相声明
// "不允许分叉"；现把换算规则收敛到本文件：字段提取与守卫条件留在各调用方
// （流式 last-wins、累积式缓存守卫、保活路径的显式失败等差异是调用方职责），
// 缓存命名判据、扣减口径、输出合并与 TTL 推导只在这里改。
// 三家 output 侧语义对照与官方证据见 types.ClaudeOutputTokensDetails。
package tokenusage

import (
	"fmt"

	"insistanan/api-proxy/internal/protocol/types"
)

// UncachedInputTokens 把本次上报的含缓存 input 总量换算成 uncached 口径。
// 只适用于 subset 式缓存命名（OpenAI cached_tokens / prompt_tokens_details.cached_tokens /
// Gemini cachedContentTokenCount）：cached ⊆ input，上游报的 input 是总量，必须减。
// Anthropic 式 cache_read_input_tokens 命名下 input 本就按 uncached 上报，调用方不得
// 使用本函数，否则双减（对照 converters 的 TestExtractUsageMetrics_ClaudeCacheReadDoesNotDoubleSubtract）。
//
// 减法绑定本次上报值而非换算结果，流式重复调用幂等：本 chunk 报了 input 就重算一次
// 完整减法，没报就保留上一轮已减的值。cached 超过 input 的异常回包钳制到 0，负数不能
// 流进客户端上下文估算与 sqlite 指标；需要把异常回包显式报错的调用方（如保活路径的
// usageNumbers 范围校验）不使用本函数，保留自己的减法与失败路径。
func UncachedInputTokens(reportedInput, cachedTokens int) int {
	input := reportedInput - cachedTokens
	if input < 0 {
		return 0
	}
	return input
}

// TotalInputTokens 返回本次输入的 token 总量。
//
// 上游对 input 的报法不一致，且同一代理的链路上两种都会出现：
//   - 未缓存式（Anthropic 原生、经 OpenAI/Gemini 转换后的 usage）：input 只是未缓存
//     余量，缓存量需要另外相加；
//   - 总量式（DeepSeek 等中转，以及部分以 input_tokens 报整段上下文规模的兼容层）：
//     input 已含缓存读取，cache_read/cache_creation 是它的子集。
//
// 判据用 cacheRead > input：未缓存式下缓存前缀远大于本轮余量，成立时三者求和；
// 否则按总量式处理，分母取 input 与 read+creation 的较大者——兼容 cache_creation
// 未被计入 input 的上游，也保证缓存量超过 input 的异常回包不会把比例放大到 100% 以上。
func TotalInputTokens(input, cacheRead, cacheCreation int64) int64 {
	if cacheRead > input {
		return input + cacheRead + cacheCreation
	}
	if cached := cacheRead + cacheCreation; cached > input {
		return cached
	}
	return input
}

// ObservedInputTokens 优先使用已确认的总量；没有总量时才估算旧记录或兼容回包。
// 新写入的总量由 AttemptNumbers 校验，这里不再重复判断。
// 汇总时间窗口须逐条调用后再求和：同一窗口常混有两种上游口径，先求和再估算会算错。
func ObservedInputTokens(reportedTotal, input, cacheRead, cacheCreation int64) int64 {
	if reportedTotal > 0 {
		return reportedTotal
	}
	return TotalInputTokens(input, cacheRead, cacheCreation)
}

// SubsetCacheInput 返回 subset 式缓存命名（cached ⊆ input）下上游报告的输入总量，
// 以及缓存超过上报输入、无法归属时保留的原始输入。没有缓存时总量就是未缓存量，不单独保存。
func SubsetCacheInput(reportedInput, cached int) (total int, unattributed *int) {
	if cached <= 0 {
		return 0, nil
	}
	return reportedInput, UnattributedCacheInput(reportedInput, cached)
}

// AttemptTokens 是一次上游尝试写入请求日志、渠道指标与用量账本的输入口径。
type AttemptTokens struct {
	Input         int64
	CacheRead     int64
	CacheCreation int64
	InputTotal    int64
}

// AttemptNumbers 统一三处落盘的取值：Input 缺失时用 Prompt，创建量缺失时汇总 5m/1h；
// 缓存无法归属本次输入时改记原始输入、读取记 0，避免三处总量与命中率不一致。
// 上游报告的总量小于缓存量属于数据异常：返回错误由调用方带上下文记录，
// 此时 InputTotal 按各项估算，其余字段照常可用。
func AttemptNumbers(u *types.Usage) (AttemptTokens, error) {
	if u == nil {
		return AttemptTokens{}, nil
	}
	input := u.InputTokens
	if input <= 0 {
		input = u.PromptTokens
	}
	creation := u.CacheCreationInputTokens
	if creation <= 0 {
		creation = u.CacheCreation5mInputTokens + u.CacheCreation1hInputTokens
	}
	read := u.CacheReadInputTokens
	if u.UnattributedCacheInput != nil {
		input, read = *u.UnattributedCacheInput, 0
	}
	t := AttemptTokens{Input: int64(input), CacheRead: int64(read), CacheCreation: int64(creation)}
	reported := int64(u.InputTotalTokens)
	if cached := t.CacheRead + t.CacheCreation; reported > 0 && reported < cached {
		t.InputTotal = TotalInputTokens(t.Input, t.CacheRead, t.CacheCreation)
		return t, fmt.Errorf("上游报告的输入总量 %d 小于缓存量 %d（读取 %d，创建 %d），已按各项估算为 %d",
			reported, cached, t.CacheRead, t.CacheCreation, t.InputTotal)
	}
	t.InputTotal = ObservedInputTokens(reported, t.Input, t.CacheRead, t.CacheCreation)
	return t, nil
}

// OutputTokens 读取统一 Usage 的输出量，兼容只填写旧 completion_tokens 的上游。
func OutputTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	if usage.OutputTokens > 0 {
		return usage.OutputTokens
	}
	return usage.CompletionTokens
}

// GeminiOutputTokens 返回 Gemini 语义下的完整输出。
// candidatesTokenCount 不含 thoughtsTokenCount，两者相加才是完整输出；不加会把
// thinking 模型的输出系统性低报（reasoning 重的场景缺口可达 86%）。Responses 与
// Anthropic 语义下 output_tokens 含 reasoning，因此转换目标是这两个协议时必须相加。
// 上游只报 thoughts、没报 candidates 时，candidates 为 0，结果即 thoughts 本身。
func GeminiOutputTokens(candidatesTokens, thoughtsTokens int) int {
	return candidatesTokens + thoughtsTokens
}

// ClaudeCacheTTL 由 Anthropic 缓存创建量的 TTL 明细推导标识：两档都存在为 "mixed"，
// 只有 1h 为 "1h"，只有 5m 为 "5m"，两档都缺失为 ""。cache_creation_input_tokens 总量
// 存在时明细照常参与推导，总量字段本身不改变 TTL 标识。
func ClaudeCacheTTL(cacheCreation5m, cacheCreation1h int) string {
	switch {
	case cacheCreation5m > 0 && cacheCreation1h > 0:
		return "mixed"
	case cacheCreation1h > 0:
		return "1h"
	case cacheCreation5m > 0:
		return "5m"
	default:
		return ""
	}
}
