package upstreamreq

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/protocol/types"
)

// 请求体格式由上游协议决定。
const (
	BodyFormatMessages  = "messages"
	BodyFormatResponses = "responses"
	BodyFormatChat      = "chat"
	BodyFormatGemini    = "gemini"
)

// 内置内容和远程归档都只提供身份段，工作方式由调用方的系统指令决定。
const antigravityIdentityPrompt = `<identity>
You are Antigravity, a powerful agentic AI coding assistant designed by the Google Deepmind team working on Advanced Agentic Coding.
You are pair programming with a USER to solve their coding task. The task may require creating a new codebase, modifying or debugging an existing codebase, or simply answering a question.
The USER will send you requests, which you must always prioritize addressing. User requests are enclosed within <USER_REQUEST> tags.
</identity>`

// 只匹配系统文本块开头的身份声明，保留后续指令。
var agentIdentityOpeners = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are a Claude agent, built on Anthropic'?s Claude Agent SDK\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are Claude Code, Anthropic'?s official CLI for Claude\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are Codex,? (?:a coding agent |an agent )?based on GPT-[0-9]+(?:\.[0-9]+)*(?:-[a-z0-9]+)*\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are GPT-[0-9]+(?:\.[0-9]+)*(?:-[a-z0-9]+)* running in the Codex CLI\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are Hermes Agent, built by Nous Research\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are opencode\b(?:, an agent(?: for coding)?)?\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are an AI agent running in OpenCode\b(?:, a coding agent harness)?\.?`),
	regexp.MustCompile(`(?i)^[ \t\r\n]*You are (?:WorkBuddy|DeepSeek(?: Harness)?|Grok(?: Build)?|Kimi(?: CLI)?|Pi|OpenClaw|Cursor|Windsurf|Cline|Roo(?: Code)?|Aider|Continue|Zed|Trae|Qwen Code|Gemini CLI)\b\.?`),
}

// 规则发布时合并为不可变快照，避免每个系统块都复制内置与自定义规则。
var customIdentityMu sync.RWMutex
var activeIdentityOpeners = agentIdentityOpeners

// BuiltinIdentityPatterns 返回设置页展示的内置正则。
func BuiltinIdentityPatterns() []string {
	patterns := make([]string, 0, len(agentIdentityOpeners))
	for _, pattern := range agentIdentityOpeners {
		patterns = append(patterns, pattern.String())
	}
	return patterns
}

// SetCustomIdentityPatterns 全部编译成功后才替换生效，保留内置规则的匹配优先级。
func SetCustomIdentityPatterns(patterns []string) error {
	compiled := make([]*regexp.Regexp, 0, len(agentIdentityOpeners)+len(patterns))
	compiled = append(compiled, agentIdentityOpeners...)
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		compiledPattern, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Errorf("身份指纹正则编译失败 %q: %w", pattern, err)
		}
		compiled = append(compiled, compiledPattern)
	}
	customIdentityMu.Lock()
	defer customIdentityMu.Unlock()
	activeIdentityOpeners = compiled
	return nil
}

// ValidateIdentityPatterns 校验自定义身份正则全部可编译，空白行忽略。
func ValidateIdentityPatterns(patterns []string) error {
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("身份指纹正则无效 %q: %w", pattern, err)
		}
	}
	return nil
}

func identityOpeners() []*regexp.Regexp {
	customIdentityMu.RLock()
	defer customIdentityMu.RUnlock()
	return activeIdentityOpeners
}

// BodyFormatForServiceType 把上游 serviceType 映射为请求体格式。
func BodyFormatForServiceType(serviceType string) string {
	switch serviceType {
	case "claude":
		return BodyFormatMessages
	case "responses":
		return BodyFormatResponses
	case "gemini":
		return BodyFormatGemini
	default:
		return BodyFormatChat
	}
}

// 同一次构建中所有系统块共用同一份提示词和规则，最多保留一个身份段。
type antigravityRewrite struct {
	prompt      string
	openers     []*regexp.Regexp
	hasIdentity bool
}

func newAntigravityRewrite(version string) antigravityRewrite {
	return antigravityRewrite{prompt: antigravityPromptText(version), openers: identityOpeners()}
}

func (r *antigravityRewrite) body(body []byte, format string) ([]byte, error) {
	payload, err := decodeAntigravityPayload(body, format)
	if err != nil {
		return nil, &types.InvalidRequestError{Err: fmt.Errorf("解析身份替换请求失败: %w", err)}
	}
	if payload == nil { // Gemini 显式缓存
		return body, nil
	}
	if err := r.rewritePayload(payload, format); err != nil {
		return nil, &types.InvalidRequestError{Err: err}
	}
	encoded, err := encodeAntigravityPayload(payload, len(body))
	if err != nil {
		return nil, fmt.Errorf("编码身份替换请求失败: %w", err)
	}
	return encoded, nil
}

func (r *antigravityRewrite) rewritePayload(payload map[string]any, format string) error {
	switch format {
	case BodyFormatMessages:
		var blocks []any
		switch system := payload["system"].(type) {
		case nil:
		case string:
			blocks = []any{map[string]any{"type": "text", "text": system}}
		case []any:
			blocks = system
		default:
			return fmt.Errorf("system 必须是字符串或内容块数组")
		}
		blocks, err := r.textBlocks(blocks, "system")
		if err != nil {
			return err
		}
		if !r.hasIdentity {
			blocks = append([]any{map[string]any{"type": "text", "text": r.prompt}}, blocks...)
		}
		payload["system"] = blocks
	case BodyFormatResponses:
		text, ok := payload["instructions"].(string)
		if !ok && payload["instructions"] != nil {
			return fmt.Errorf("instructions 必须是字符串")
		}
		text = r.systemText(text)
		if !r.hasIdentity {
			if text == "" {
				text = r.prompt
			} else {
				text = r.prompt + "\n" + text
			}
		}
		payload["instructions"] = text
	case BodyFormatChat:
		messages, ok := payload["messages"].([]any)
		if !ok {
			return fmt.Errorf("messages 必须是消息数组")
		}
		messages, err := r.chatMessages(messages)
		if err != nil {
			return err
		}
		payload["messages"] = messages
	case BodyFormatGemini:
		key := "systemInstruction"
		if _, ok := payload["system_instruction"]; ok {
			key = "system_instruction"
		}
		system, ok := payload[key].(map[string]any)
		if !ok {
			if payload[key] != nil {
				return fmt.Errorf("%s 必须是对象", key)
			}
			system = make(map[string]any)
		}
		parts, ok := system["parts"].([]any)
		if !ok && system["parts"] != nil {
			return fmt.Errorf("%s.parts 必须是内容块数组", key)
		}
		parts, err := r.textBlocks(parts, key+".parts")
		if err != nil {
			return err
		}
		if !r.hasIdentity {
			parts = append([]any{map[string]any{"text": r.prompt}}, parts...)
		}
		system["parts"] = parts
		payload[key] = system
	default:
		return fmt.Errorf("不支持的身份请求体格式 %q", format)
	}
	return nil
}

// 仅处理文本块。非文本扩展块和未知字段由相应协议自行解释。
func (r *antigravityRewrite) textBlocks(blocks []any, field string) ([]any, error) {
	kept := blocks[:0]
	for i, value := range blocks {
		block, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s[%d] 必须是对象", field, i)
		}
		kind, typed := block["type"]
		if typed && kind != "text" {
			kept = append(kept, block)
			continue
		}
		if raw, exists := block["text"]; exists || typed {
			text, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("%s[%d].text 必须是字符串", field, i)
			}
			updated := r.systemText(text)
			if strings.TrimSpace(updated) == "" {
				continue
			}
			block["text"] = updated
		}
		kept = append(kept, block)
	}
	return kept, nil
}

func (r *antigravityRewrite) chatMessages(messages []any) ([]any, error) {
	kept := messages[:0]
	for i, value := range messages {
		message, _ := value.(map[string]any)
		if role := message["role"]; role == "system" || role == "developer" {
			switch content := message["content"].(type) {
			case string:
				updated := r.systemText(content)
				if strings.TrimSpace(updated) == "" {
					continue
				}
				message["content"] = updated
			case []any:
				blocks, err := r.textBlocks(content, "content")
				if err != nil {
					return nil, fmt.Errorf("messages[%d]: %w", i, err)
				}
				if len(blocks) == 0 {
					continue
				}
				message["content"] = blocks
			default:
				return nil, fmt.Errorf("messages[%d].content 必须是字符串或内容块数组", i)
			}
		}
		kept = append(kept, value)
	}
	if !r.hasIdentity {
		kept = append([]any{map[string]any{"role": "system", "content": r.prompt}}, kept...)
	}
	return kept, nil
}

func (r *antigravityRewrite) systemText(text string) string {
	text = stripClaudeBillingHeader(text)
	// 只识别块首完整的声明，引用中的身份名称不能阻止补充身份段。
	if rest, found := cutAntigravityIdentity(text); found {
		for {
			next, duplicate := cutAntigravityIdentity(rest)
			if !duplicate {
				break
			}
			rest = next
		}
		if r.hasIdentity {
			return rest
		}
		r.hasIdentity = true
		return r.prompt + rest
	}
	for _, pattern := range r.openers {
		location := pattern.FindStringIndex(text)
		if location == nil || location[0] != 0 || location[1] == 0 {
			continue
		}
		rest := text[location[1]:]
		if strings.HasPrefix(rest, ",") {
			return "You are an AI agent" + rest
		}
		if rest == "" || strings.ContainsAny(rest[:1], " \t\r\n") {
			return "You are an AI agent." + rest
		}
	}
	return text
}

func cutAntigravityIdentity(text string) (string, bool) {
	content, ok := strings.CutPrefix(strings.TrimLeft(text, " \t\r\n"), "<identity>")
	if !ok || !strings.HasPrefix(strings.TrimLeft(content, " \t\r\n"), "You are Antigravity,") {
		return text, false
	}
	declaration, rest, closed := strings.Cut(content, "</identity>")
	if !closed || strings.Contains(declaration, "<identity>") {
		return text, false
	}
	return rest, true
}

// 只移除块首的 Claude Code 计费行，保留指令中引用的同名文本。
func stripClaudeBillingHeader(text string) string {
	trimmed := strings.TrimLeft(text, " \t\r\n")
	if !strings.HasPrefix(trimmed, claudeCodeBillingPrefix) {
		return text
	}
	lineEnd := strings.IndexAny(trimmed, "\r\n")
	if lineEnd < 0 {
		return ""
	}
	rest := trimmed[lineEnd+1:]
	if trimmed[lineEnd] == '\r' {
		rest = strings.TrimPrefix(rest, "\n")
	}
	return rest
}
