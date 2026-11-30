// 本文件是 usage JSON 对象定位与缓存字段命名判据的唯一出处。
// api/streams/messages 只负责"何时补全、何时校验"；字段名、OpenAI 缓存明细回退
// 与 Anthropic 缓存字段清单在这里维护，避免多处各写一份。
package tokenusage

import "encoding/json"

const (
	usageTopLocation     = "顶层usage"
	usageMessageLocation = "message.usage"
)

// usage 对象中本包认识的字段名。
const (
	FieldUsage        = "usage"
	FieldMessage      = "message"
	FieldIterations   = "iterations"
	FieldInputTokens  = "input_tokens"
	FieldOutputTokens = "output_tokens"

	FieldCacheRead       = "cache_read_input_tokens"
	FieldCacheCreation   = "cache_creation_input_tokens"
	FieldCacheCreation5m = "cache_creation_5m_input_tokens"
	FieldCacheCreation1h = "cache_creation_1h_input_tokens"
	FieldCacheTTL        = "cache_ttl"

	FieldInputTokensDetails  = "input_tokens_details"
	FieldPromptTokensDetails = "prompt_tokens_details"
	FieldCachedTokens        = "cached_tokens"
)

// UsageObject 是事件中定位到的一个 usage 对象及其位置，位置仅用于日志。
type UsageObject struct {
	Object   map[string]interface{}
	Location string
}

// TopLevelUsage 返回事件顶层的 usage 对象。
func TopLevelUsage(data map[string]interface{}) (map[string]interface{}, bool) {
	usage, ok := data[FieldUsage].(map[string]interface{})
	return usage, ok
}

// MessageUsage 返回 message.usage 对象，用于 message_start 这类把 usage 嵌在 message 内的事件。
func MessageUsage(data map[string]interface{}) (map[string]interface{}, bool) {
	message, _ := data[FieldMessage].(map[string]interface{})
	return TopLevelUsage(message)
}

// UsageObjectsInEvent 按固定顺序返回事件中的 usage 对象：顶层 usage 在前，message.usage 在后。
// 只做定位，不判断字段是否完整。
func UsageObjectsInEvent(data map[string]interface{}) []UsageObject {
	var objects []UsageObject
	if usage, ok := TopLevelUsage(data); ok {
		objects = append(objects, UsageObject{Object: usage, Location: usageTopLocation})
	}
	if usage, ok := MessageUsage(data); ok {
		objects = append(objects, UsageObject{Object: usage, Location: usageMessageLocation})
	}
	return objects
}

// FirstUsageObject 返回第一个 usage 对象，供只关心单一 usage 的调用方使用。
func FirstUsageObject(data map[string]interface{}) (UsageObject, bool) {
	if usage, ok := TopLevelUsage(data); ok {
		return UsageObject{Object: usage, Location: usageTopLocation}, true
	}
	if usage, ok := MessageUsage(data); ok {
		return UsageObject{Object: usage, Location: usageMessageLocation}, true
	}
	return UsageObject{}, false
}

// TokenValue 以整数读取 usage 中的 token 字段；缺失或类型不可用时返回 0。
func TokenValue(usage map[string]interface{}, key string) int {
	switch value := usage[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case int64:
		return int(value)
	case json.Number:
		if parsed, err := value.Int64(); err == nil {
			return int(parsed)
		}
	}
	return 0
}

// CachedTokens 返回 OpenAI 语义的缓存读取量：优先 input_tokens_details.cached_tokens，
// 缺失时回退 prompt_tokens_details.cached_tokens。Anthropic 的 cache_read_input_tokens
// 是独立字段，不经过本函数。
func CachedTokens(usage map[string]interface{}) int {
	if cached := detailCachedTokens(usage[FieldInputTokensDetails]); cached > 0 {
		return cached
	}
	return detailCachedTokens(usage[FieldPromptTokensDetails])
}

func detailCachedTokens(raw interface{}) int {
	details, ok := raw.(map[string]interface{})
	if !ok {
		return 0
	}
	return TokenValue(details, FieldCachedTokens)
}

// AnthropicCacheFields 是缓存量不可信时需要一并清除的字段；新增缓存档位时只改这里。
var AnthropicCacheFields = []string{
	FieldCacheRead,
	FieldCacheCreation,
	FieldCacheCreation5m,
	FieldCacheCreation1h,
	FieldCacheTTL,
	FieldInputTokensDetails,
	FieldPromptTokensDetails,
}

// ClearAnthropicCacheFields 清除客户端副本中的 Anthropic 缓存字段。
func ClearAnthropicCacheFields(usage map[string]interface{}) {
	for _, key := range AnthropicCacheFields {
		delete(usage, key)
	}
}
