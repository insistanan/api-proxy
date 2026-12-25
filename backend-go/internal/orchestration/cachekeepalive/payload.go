package cachekeepalive

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

var errNoCacheControl = errors.New("请求没有显式缓存控制")

func prepareBody(s *snapshot) ([]byte, string, time.Duration, error) {
	reader, err := s.source.Open()
	if err != nil {
		return nil, "", 0, fmt.Errorf("读取保活候选正文失败: %w", err)
	}
	if reader == nil {
		return nil, "", 0, errors.New("保活候选未提供正文 reader")
	}
	body, readErr := utils.ReadAllWithLimit(reader, -1, MaxBodyBytes)
	err = errors.Join(readErr, reader.Close())
	if err != nil {
		return nil, "", 0, fmt.Errorf("读取保活候选正文失败: %w", err)
	}
	if len(body) > MaxBodyBytes || int64(len(body)) != s.source.Size || !gjson.ValidBytes(body) {
		return nil, "", 0, errors.New("保活候选正文不完整或超过大小上限")
	}
	root := gjson.ParseBytes(body)
	s.stream = root.Get("stream").Bool()
	s.mode = "prefix"
	switch s.source.Upstream.ServiceType {
	case "openai":
		return prepareChatBody(s, body, root)
	case "responses":
		return prepareResponsesBody(s, body, root)
	case "gemini":
		return prepareGeminiBody(s, body, root)
	case "claude":
	default:
		return nil, "", 0, errors.New("实际请求协议不支持缓存保活")
	}
	model := root.Get("model").String()
	messages := root.Get("messages")
	if model == "" || !messages.IsArray() || len(messages.Array()) == 0 {
		return nil, "", 0, errors.New("保活候选缺少完整模型和消息上下文")
	}
	if servers := root.Get("mcp_servers"); servers.Exists() && servers.Type != gjson.Null && (!servers.IsArray() || len(servers.Array()) > 0) {
		return nil, "", 0, errors.New("原请求配置了远程 MCP 服务，心跳可能额外执行工具，停止保活")
	}
	if container := root.Get("container"); container.Exists() && container.Type != gjson.Null {
		return nil, "", 0, errors.New("原请求配置了服务端执行容器，心跳可能改变容器状态，停止保活")
	}
	if err := checkClaudeKeepaliveContext(root.Get("context_management")); err != nil {
		return nil, "", 0, err
	}
	for _, tool := range root.Get("tools").Array() {
		kind := tool.Get("type").String()
		if kind != "" && kind != "custom" {
			return nil, "", 0, errors.New("包含服务端或特殊工具的请求暂不支持自动保活")
		}
	}
	if root.Get("thinking.type").String() == "enabled" &&
		root.Get("thinking.budget_tokens").Int() >= int64(s.policy.MaxOutputTokens) {
		return nil, "", 0, errors.New("思考预算不小于保活输出上限；保留原思考配置并跳过本轮")
	}
	// 缓存断点沿用原请求，避免改变 tools、system、thinking 或 tool_choice。
	ttl, err := cacheTTL(root)
	if errors.Is(err, errNoCacheControl) {
		s.mode, ttl = "implicit", 0
	} else if err != nil {
		return nil, "", 0, err
	}
	if ttl > 0 && time.Duration(s.policy.IntervalSeconds)*time.Second >= ttl-expiryMargin {
		return nil, "", 0, errors.New("保活间隔未给实际缓存 TTL 留出至少 15 秒余量")
	}
	for _, change := range []struct {
		path  string
		value any
	}{
		{"stream", s.stream},
		{"max_tokens", s.policy.MaxOutputTokens},
		{"messages.-1", map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": s.policy.Prompt}}}},
	} {
		body, err = sjson.SetBytes(body, change.path, change.value)
		if err != nil {
			return nil, "", 0, fmt.Errorf("构造缓存保活正文失败: %w", err)
		}
	}
	return body, model, ttl, nil
}

// Claude Code 的 keep: all 只要求保留思考历史，不会清理缓存前缀。
// 原样保留这些配置；真正清理或压缩历史的策略仍不能用于固定前缀的心跳。
func checkClaudeKeepaliveContext(value gjson.Result) error {
	if !value.Exists() || value.Type == gjson.Null {
		return nil
	}
	if !value.IsObject() {
		return errors.New("context_management 格式无效，无法确认心跳是否保留历史")
	}
	for field := range value.Map() {
		if field != "edits" {
			return errors.New("context_management 包含未知选项，无法确认心跳是否保留历史")
		}
	}
	edits := value.Get("edits")
	if !edits.Exists() {
		return nil
	}
	if !edits.IsArray() {
		return errors.New("context_management.edits 不是数组，无法确认心跳是否保留历史")
	}
	for _, edit := range edits.Array() {
		switch edit.Get("type").String() {
		case "clear_thinking_20251015":
			keep := edit.Get("keep")
			all := keep.Type == gjson.String && keep.String() == "all" ||
				keep.IsObject() && len(keep.Map()) == 1 && keep.Get("type").String() == "all"
			if !all {
				return errors.New("原请求要求清理历史思考，可能改变缓存前缀；仅保留全部思考（keep: all）时支持保活")
			}
			if len(edit.Map()) != 2 {
				return errors.New("历史思考保留策略包含未知选项，无法确认心跳是否保留历史")
			}
		case "clear_tool_uses_20250919":
			return errors.New("原请求要求清理历史工具记录，可能改变缓存前缀，停止保活")
		case "compact_20260112":
			return errors.New("原请求启用了服务端历史压缩，可能改变缓存前缀，停止保活")
		default:
			return errors.New("原请求包含无法识别的历史处理策略，无法确认心跳是否保留历史")
		}
	}
	return nil
}

func cacheTTL(root gjson.Result) (time.Duration, error) {
	var controls []gjson.Result
	if control := root.Get("cache_control"); control.Exists() {
		controls = append(controls, control)
	}
	for _, field := range []string{"tools", "system"} {
		for _, block := range root.Get(field).Array() {
			if control := block.Get("cache_control"); control.Exists() {
				controls = append(controls, control)
			}
		}
	}
	for _, message := range root.Get("messages").Array() {
		for _, block := range message.Get("content").Array() {
			if control := block.Get("cache_control"); control.Exists() {
				controls = append(controls, control)
			}
		}
	}
	if len(controls) == 0 {
		return 0, errNoCacheControl
	}
	ttl := time.Hour
	for _, control := range controls {
		if control.Get("type").String() != "ephemeral" {
			return 0, errors.New("请求使用了不支持的缓存类型")
		}
		switch control.Get("ttl").String() {
		case "", "5m":
			ttl = 5 * time.Minute
		case "1h":
		default:
			return 0, errors.New("请求使用了无法识别的缓存 TTL")
		}
	}
	return ttl, nil
}

func usageNumbers(usage *types.Usage) (tokens tokenusage.AttemptTokens, output int64, err error) {
	if usage == nil || usage.Estimated || usage.UnattributedCacheInput != nil {
		return tokens, 0, errors.New("上游未返回可信的缓存用量，停止保活")
	}
	for _, value := range []int{usage.InputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens,
		usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens, usage.OutputTokens} {
		if value < 0 || value > 1000000000 {
			return tokens, 0, errors.New("上游返回的缓存用量超出有效范围")
		}
	}
	tokens, err = tokenusage.AttemptNumbers(usage)
	if err != nil {
		return tokenusage.AttemptTokens{}, 0, err
	}
	if tokens.Input+tokens.CacheRead+tokens.CacheCreation == 0 {
		return tokens, 0, errors.New("上游未返回有效输入用量，停止保活")
	}
	return tokens, int64(usage.OutputTokens), nil
}

type bodyChange struct {
	path  string
	value any
}

func changeBody(body []byte, remove []string, changes ...bodyChange) ([]byte, error) {
	var err error
	for _, path := range remove {
		body, err = sjson.DeleteBytes(body, path)
		if err != nil {
			return nil, fmt.Errorf("移除保活请求参数 %s: %w", path, err)
		}
	}
	for _, change := range changes {
		body, err = sjson.SetBytes(body, change.path, change.value)
		if err != nil {
			return nil, fmt.Errorf("设置保活请求参数 %s: %w", change.path, err)
		}
	}
	return body, nil
}

func implicitTTL(root gjson.Result) (time.Duration, error) {
	switch root.Get("prompt_cache_retention").String() {
	case "", "in_memory":
		// 使用最短常见空闲窗口；兼容服务的真实淘汰策略仍以命中反馈为准。
		return 5 * time.Minute, nil
	case "24h":
		return 24 * time.Hour, nil
	default:
		return 0, errors.New("无法识别上游的 prompt_cache_retention")
	}
}

func checkInterval(s *snapshot, ttl time.Duration) error {
	if ttl > 0 && time.Duration(s.policy.IntervalSeconds)*time.Second >= ttl-expiryMargin {
		return errors.New("保活间隔未给实际缓存窗口留出至少 15 秒余量")
	}
	return nil
}

func prepareChatBody(s *snapshot, body []byte, root gjson.Result) ([]byte, string, time.Duration, error) {
	model := root.Get("model").String()
	if model == "" || !root.Get("messages").IsArray() || root.Get("messages.#").Int() == 0 {
		return nil, "", 0, errors.New("Chat 保活候选缺少模型或消息")
	}
	if root.Get("audio").Exists() {
		return nil, "", 0, errors.New("音频输出不适用文本缓存保活")
	}
	for _, tool := range root.Get("tools").Array() {
		if kind := tool.Get("type").String(); kind != "function" && kind != "custom" {
			return nil, "", 0, errors.New("Chat 保活不执行服务端工具")
		}
	}
	ttl, err := implicitTTL(root)
	if err != nil {
		return nil, "", 0, err
	}
	if err := checkInterval(s, ttl); err != nil {
		return nil, "", 0, err
	}
	s.mode = "implicit"
	limit := "max_completion_tokens"
	remove := []string{"max_tokens"}
	// 请求只带 max_tokens 时沿用该字段；两个互斥字段不同时发送。
	if root.Get("max_tokens").Exists() && !root.Get("max_completion_tokens").Exists() {
		limit, remove = "max_tokens", []string{"max_completion_tokens"}
	}
	if !s.stream {
		remove = append(remove, "stream_options")
	}
	changes := []bodyChange{{limit, s.policy.MaxOutputTokens}, {"n", 1},
		{"messages.-1", map[string]any{"role": "user", "content": s.policy.Prompt}}}
	if root.Get("store").Exists() {
		changes = append(changes, bodyChange{"store", false})
	}
	if s.stream {
		changes = append(changes, bodyChange{"stream_options.include_usage", true})
	}
	body, err = changeBody(body, remove, changes...)
	return body, model, ttl, err
}

func prepareResponsesBody(s *snapshot, body []byte, root gjson.Result) ([]byte, string, time.Duration, error) {
	model := root.Get("model").String()
	input := root.Get("input")
	if model == "" || (!input.IsArray() && input.Type != gjson.String) {
		return nil, "", 0, errors.New("Responses 保活候选缺少模型或可重放的 input")
	}
	// previous_response_id 指向固定历史，原样保留；conversation 是可变服务端状态。
	if value := root.Get("conversation"); value.Exists() && value.Type != gjson.Null {
		return nil, "", 0, errors.New("Responses conversation 会自动写入共享历史，无法隔离心跳；请使用完整 input 或 previous_response_id")
	}
	for _, tool := range root.Get("tools").Array() {
		if kind := tool.Get("type").String(); kind != "function" && kind != "custom" {
			return nil, "", 0, errors.New("Responses 保活不执行搜索、MCP、计算机或其他服务端工具")
		}
	}
	if root.Get("context_management").Exists() {
		return nil, "", 0, errors.New("Responses 自动上下文压缩会改变缓存前缀，跳过本轮保活")
	}
	ttl, err := implicitTTL(root)
	if err != nil {
		return nil, "", 0, err
	}
	if err := checkInterval(s, ttl); err != nil {
		return nil, "", 0, err
	}
	s.mode = "implicit"
	if input.Type == gjson.String {
		body, err = sjson.SetBytes(body, "input", []map[string]any{{"role": "user", "content": input.String()}})
		if err != nil {
			return nil, "", 0, err
		}
	}
	body, err = changeBody(body, nil, bodyChange{"max_output_tokens", s.policy.MaxOutputTokens},
		bodyChange{"store", false}, bodyChange{"background", false},
		bodyChange{"input.-1", map[string]any{"role": "user", "content": []map[string]string{{"type": "input_text", "text": s.policy.Prompt}}}})
	return body, model, ttl, err
}

var cacheResourceName = regexp.MustCompile(`^cachedContents/[A-Za-z0-9_-]+$`)

func prepareGeminiBody(s *snapshot, body []byte, root gjson.Result) ([]byte, string, time.Duration, error) {
	u, err := url.Parse(s.source.URL)
	if err != nil {
		return nil, "", 0, errors.New("Gemini 上游地址无效")
	}
	index := strings.LastIndex(u.Path, "/models/")
	if index < 0 {
		return nil, "", 0, errors.New("Gemini 上游地址缺少可识别的模型端点")
	}
	modelAction := u.Path[index+len("/models/"):]
	separator := strings.LastIndex(modelAction, ":")
	if separator <= 0 {
		return nil, "", 0, errors.New("Gemini 上游不是内容生成端点")
	}
	model, action := modelAction[:separator], modelAction[separator+1:]
	if action != "generateContent" && action != "streamGenerateContent" {
		return nil, "", 0, errors.New("Gemini 上游不是内容生成端点")
	}
	s.stream = action == "streamGenerateContent"
	var cache gjson.Result
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.String() {
		case "cachedContent", "cached_content":
			if cache.Exists() {
				err = errors.New("Gemini 保活候选包含多个缓存引用")
				return false
			}
			cache = value
		}
		return true
	})
	if err != nil {
		return nil, "", 0, err
	}
	if cache.Type != gjson.String && cache.Type != gjson.Null {
		return nil, "", 0, errors.New("Gemini 缓存引用必须是字符串")
	}
	if cached := cache.Str; cached != "" {
		if !cacheResourceName.MatchString(cached) {
			return nil, "", 0, errors.New("Gemini 缓存资源名不属于当前 API 的 cachedContents 命名空间")
		}
		u.Path, u.RawPath = u.Path[:index]+"/"+cached, ""
		query := u.Query()
		query.Del("alt")
		u.RawQuery = query.Encode()
		s.cacheName, s.cacheURL, s.mode = cached, u.String(), "explicit"
		// 显式缓存只更新到期时间，不调用模型、不执行工具、不改对话。
		return []byte(`{}`), model, 0, nil
	}
	if !root.Get("contents").IsArray() || root.Get("contents.#").Int() == 0 {
		return nil, "", 0, errors.New("Gemini 保活候选缺少 contents")
	}
	for _, tool := range root.Get("tools").Array() {
		invalid := false
		tool.ForEach(func(key, _ gjson.Result) bool {
			invalid = key.String() != "functionDeclarations" && key.String() != "function_declarations"
			return !invalid
		})
		if invalid {
			return nil, "", 0, errors.New("Gemini 保活不执行搜索、代码执行或其他服务端工具")
		}
	}
	if root.Get("generationConfig.thinkingConfig.thinkingBudget").Int() >= int64(s.policy.MaxOutputTokens) {
		return nil, "", 0, errors.New("Gemini 思考预算不小于保活输出上限")
	}
	for _, modality := range root.Get("generationConfig.responseModalities").Array() {
		if modality.String() != "TEXT" {
			return nil, "", 0, errors.New("Gemini 图片或音频生成不适用文本缓存保活")
		}
	}
	s.mode = "implicit"
	body, err = changeBody(body, nil, bodyChange{"generationConfig.maxOutputTokens", s.policy.MaxOutputTokens},
		bodyChange{"generationConfig.candidateCount", 1},
		bodyChange{"contents.-1", map[string]any{"role": "user", "parts": []map[string]string{{"text": s.policy.Prompt}}}})
	// Gemini 隐式缓存没有公开的固定空闲 TTL，不能把五分钟当作保证。
	return body, model, 0, err
}
