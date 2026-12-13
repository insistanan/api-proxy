package sensitive

import (
	"encoding/json"
	"fmt"
	"strings"
)

// StreamRestorer 对一个逻辑文本通道执行增量精确还原。它只暂存可能成为
// 当前 Vault 占位符的尾部前缀，普通文本立即返回。
type StreamRestorer struct {
	vault              *Vault
	pending            string
	previousSourceByte byte
	hasPreviousSource  bool
	jsonEncoded        bool
}

func NewStreamRestorer(vault *Vault) *StreamRestorer {
	return &StreamRestorer{vault: vault}
}

// NewJSONStreamRestorer 用于工具参数的 JSON 文本增量，只对还原的明文做 JSON 字符串转义。
func NewJSONStreamRestorer(vault *Vault) *StreamRestorer {
	return &StreamRestorer{vault: vault, jsonEncoded: true}
}

func (r *StreamRestorer) encodeOriginal(original string) string {
	if !r.jsonEncoded {
		return original
	}
	encoded, err := json.Marshal(original)
	if err != nil {
		r.vault.mu.Lock()
		r.vault.err = fmt.Errorf("编码已还原工具参数失败: %w", err)
		r.vault.mu.Unlock()
		return ""
	}
	return string(encoded[1 : len(encoded)-1])
}

// MayStartOrContainMasked 快速判定文本是否可能包含完整占位符或以 "MASKED_" 的非空真前缀结尾。
// 当返回 false 且 StreamRestorer 无 pending 时，Feed 必然原样返回文本，只需更新左边界。
func MayStartOrContainMasked(s string) bool {
	if strings.IndexByte(s, 'M') < 0 {
		return false
	}
	if strings.Contains(s, "MASKED_") {
		return true
	}
	const prefix = "MASKED_"
	n := len(s)
	maxLen := len(prefix) - 1
	if n < maxLen {
		maxLen = n
	}
	for k := 1; k <= maxLen; k++ {
		if s[n-k] == 'M' && strings.HasPrefix(prefix, s[n-k:]) {
			return true
		}
	}
	return false
}

// ConsumeUnchanged 在调用方已确认无 pending 且 MayStartOrContainMasked 为 false 时，
// 仅更新源文本左边界状态，跳过完整扫描。
func (r *StreamRestorer) ConsumeUnchanged(fragment string) {
	if r == nil {
		return
	}
	r.consumeSource(fragment)
}

func (r *StreamRestorer) Feed(fragment string) string {
	if r == nil || r.vault == nil {
		return fragment
	}
	// 普通片段直接返回，仍更新源文本边界，避免把下一片段的标识符后缀误还原。
	if r.pending == "" && !MayStartOrContainMasked(fragment) {
		r.consumeSource(fragment)
		return fragment
	}
	input := r.pending + fragment
	r.pending = ""
	var output strings.Builder
	for len(input) > 0 {
		if input[0] != 'M' {
			end := strings.IndexByte(input, 'M')
			if end < 0 {
				end = len(input)
			}
			output.WriteString(input[:end])
			r.consumeSource(input[:end])
			input = input[end:]
			continue
		}
		if input[0] == 'M' && r.validLeftBoundary() {
			const prefix = "MASKED_"
			if len(input) < len(prefix) && strings.HasPrefix(prefix, input) {
				r.pending = strings.Clone(input)
				break
			}
			if strings.HasPrefix(input, prefix) {
				end := len(prefix)
				for end < len(input) && end <= maxPlaceholderBytes && isPlaceholderIdentifierByte(input[end]) {
					end++
				}
				if end == len(input) && end <= maxPlaceholderBytes {
					r.pending = strings.Clone(input)
					break
				}
				if end <= maxPlaceholderBytes {
					token := input[:end]
					if reservedPlaceholderPattern.FindString(token) == token {
						if original, ok := r.vault.lookupPlaceholder(token); ok {
							output.WriteString(r.encodeOriginal(original))
							r.consumeSource(token)
							input = input[end:]
							continue
						}
					}
				}
			}
		}
		output.WriteByte(input[0])
		r.previousSourceByte = input[0]
		r.hasPreviousSource = true
		input = input[1:]
	}
	return output.String()
}

func (r *StreamRestorer) validLeftBoundary() bool {
	return !r.hasPreviousSource || !isPlaceholderIdentifierByte(r.previousSourceByte)
}

func (r *StreamRestorer) consumeSource(value string) {
	if value == "" {
		return
	}
	r.previousSourceByte = value[len(value)-1]
	r.hasPreviousSource = true
}

func isPlaceholderIdentifierByte(value byte) bool {
	return value >= 'a' && value <= 'z' ||
		value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' ||
		value == '_'
}

func (r *StreamRestorer) Pending() bool {
	return r != nil && r.pending != ""
}

func (r *StreamRestorer) Flush() string {
	if r == nil {
		return ""
	}
	pending := r.pending
	r.pending = ""
	if pending != "" && r.vault != nil && r.validLeftBoundary() && reservedPlaceholderPattern.FindString(pending) == pending {
		if original, ok := r.vault.lookupPlaceholder(pending); ok {
			r.consumeSource(pending)
			return r.encodeOriginal(original)
		}
	}
	r.consumeSource(pending)
	return pending
}
