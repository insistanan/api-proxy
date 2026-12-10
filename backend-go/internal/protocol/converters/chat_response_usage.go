package converters

import (
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/tokenusage"
)

type chatResponseUsage struct {
	input, output, total, cached, reasoning, thoughts int64
	cacheCreation, cache5m, cache1h                   int64
}

func (u *chatResponseUsage) apply(usage gjson.Result, nonStream bool) {
	if !usage.Exists() {
		return
	}
	set := func(key string, target *int64) {
		if v := usage.Get(key); v.Exists() {
			*target = v.Int()
		}
	}
	prompt := usage.Get("prompt_tokens")
	openAICached := usage.Get("prompt_tokens_details.cached_tokens")
	subset := false
	if nonStream {
		u.total = usage.Get("total_tokens").Int()
		if prompt.Int() > 0 {
			u.cached = openAICached.Int()
			u.input = int64(tokenusage.UncachedInputTokens(int(prompt.Int()), int(u.cached)))
			subset = u.cached > 0
		}
	} else {
		// 流式保留含缓存输入，最终交付时按完整用量归一。
		if prompt.Exists() {
			u.input = prompt.Int()
		}
		if openAICached.Exists() {
			u.cached = openAICached.Int()
		}
	}
	if !subset {
		set("input_tokens", &u.input)
	}
	set("completion_tokens", &u.output)
	set("output_tokens", &u.output)
	set("completion_tokens_details.reasoning_tokens", &u.reasoning)
	set("cache_read_input_tokens", &u.cached)
	set("cache_creation_input_tokens", &u.cacheCreation)
	set("cache_creation_5m_input_tokens", &u.cache5m)
	set("cache_creation_1h_input_tokens", &u.cache1h)

	if v := usage.Get("promptTokenCount"); v.Exists() {
		u.cached = usage.Get("cachedContentTokenCount").Int()
		u.input = int64(tokenusage.UncachedInputTokens(int(v.Int()), int(u.cached)))
	}
	// 流式 Gemini 可能先给 thinking 用量，随后才给正文用量。
	if v := usage.Get("thoughtsTokenCount"); v.Exists() {
		u.thoughts = v.Int()
		if !nonStream || u.thoughts > 0 {
			u.reasoning = u.thoughts
		}
	}
	if v := usage.Get("candidatesTokenCount"); v.Exists() {
		u.output = int64(tokenusage.GeminiOutputTokens(int(v.Int()), int(u.thoughts)))
	}
}

func (u chatResponseUsage) wire(reasoningBytes int, nonStream bool) map[string]any {
	total := u.total
	if total == 0 {
		total = u.input + u.output
	}
	usage := map[string]any{"input_tokens": u.input, "output_tokens": u.output, "total_tokens": total}
	if u.cached > 0 {
		usage["input_tokens_details"] = map[string]any{"cached_tokens": u.cached}
		usage["cache_read_input_tokens"] = u.cached
	} else if nonStream {
		usage["input_tokens_details"] = map[string]any{"cached_tokens": 0}
	}
	reasoning := u.reasoning
	if reasoning == 0 {
		reasoning = int64(reasoningBytes / 4)
	}
	if reasoning > 0 {
		usage["output_tokens_details"] = map[string]any{"reasoning_tokens": reasoning}
	} else if nonStream {
		usage["output_tokens_details"] = map[string]any{}
	}
	if u.cacheCreation > 0 {
		usage["cache_creation_input_tokens"] = u.cacheCreation
	}
	if u.cache5m > 0 {
		usage["cache_creation_5m_input_tokens"] = u.cache5m
	}
	if u.cache1h > 0 {
		usage["cache_creation_1h_input_tokens"] = u.cache1h
	}
	if ttl := tokenusage.ClaudeCacheTTL(int(u.cache5m), int(u.cache1h)); ttl != "" {
		usage["cache_ttl"] = ttl
	}
	return usage
}
