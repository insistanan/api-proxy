// Package pimodels 提供 Pi 系列客户端 models.json 共享的供应商与模型结构。
// 结构保留未知字段以支持原文件往返，具体校验规则由各客户端自行实现。
package pimodels

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"unicode"
)

// KeyProvider 是 models.json 根节点下供应商映射的字段名。
const KeyProvider = "providers"

// ModelCost 是 models.json 中模型的百万 token 费用（美元）。
type ModelCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
}

// ModelConfig 是 models.json 中 provider 下单个模型的编辑视图。
type ModelConfig struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name,omitempty"`
	API              string                     `json:"api,omitempty"`
	BaseURL          string                     `json:"baseUrl,omitempty"`
	Reasoning        *bool                      `json:"reasoning,omitempty"`
	ThinkingLevelMap map[string]*string         `json:"thinkingLevelMap,omitempty"`
	Input            []string                   `json:"input,omitempty"`
	ContextWindow    *int64                     `json:"contextWindow,omitempty"`
	MaxTokens        *int64                     `json:"maxTokens,omitempty"`
	Cost             *ModelCost                 `json:"cost,omitempty"`
	Headers          map[string]string          `json:"headers,omitempty"`
	Compat           map[string]any             `json:"compat,omitempty"`
	Extra            map[string]json.RawMessage `json:"-"`
}

// ProviderConfig 是 models.json 中单个 provider 的编辑视图。
type ProviderConfig struct {
	Name           string                     `json:"name,omitempty"`
	BaseURL        string                     `json:"baseUrl,omitempty"`
	API            string                     `json:"api,omitempty"`
	APIKey         string                     `json:"apiKey,omitempty"`
	OAuth          string                     `json:"-"`
	AuthHeader     *bool                      `json:"authHeader,omitempty"`
	Headers        map[string]string          `json:"headers,omitempty"`
	Compat         map[string]any             `json:"compat,omitempty"`
	Models         []ModelConfig              `json:"models,omitempty"`
	ModelOverrides map[string]json.RawMessage `json:"modelOverrides,omitempty"`
	Extra          map[string]json.RawMessage `json:"-"`
}

var providerKnownFields = []string{"name", "baseUrl", "api", "apiKey", "authHeader", "headers", "compat", "models", "modelOverrides"}
var modelKnownFields = []string{"id", "name", "api", "baseUrl", "reasoning", "thinkingLevelMap", "input", "contextWindow", "maxTokens", "cost", "headers", "compat"}

// UnmarshalJSON 保留模型上的未知字段。
func (m *ModelConfig) UnmarshalJSON(data []byte) error {
	type plain ModelConfig
	decoded, extra, err := decodeConfigObject[plain](data, "model", modelKnownFields...)
	if err == nil {
		*m = ModelConfig(decoded)
		m.Extra = extra
	}
	return err
}

func (m ModelConfig) MarshalJSON() ([]byte, error) {
	type plain ModelConfig
	return encodeConfigObject(plain(m), m.Extra)
}

// UnmarshalJSON 保留 provider 上的未知字段；oauth 为字符串时单独解析，非字符串仍作为未知字段往返保留。
func (p *ProviderConfig) UnmarshalJSON(data []byte) error {
	type plain ProviderConfig
	decoded, extra, err := decodeConfigObject[plain](data, "provider", providerKnownFields...)
	if err != nil {
		return err
	}
	if raw, exists := extra["oauth"]; exists {
		var oauth string
		if err := json.Unmarshal(raw, &oauth); err == nil {
			decoded.OAuth = oauth
			delete(extra, "oauth")
		}
	}
	*p = ProviderConfig(decoded)
	p.Extra = extra
	return nil
}

func (p ProviderConfig) MarshalJSON() ([]byte, error) {
	type plain ProviderConfig
	data, err := encodeConfigObject(plain(p), p.Extra)
	if err != nil || p.OAuth == "" {
		return data, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	oauth, err := json.Marshal(p.OAuth)
	if err != nil {
		return nil, err
	}
	fields["oauth"] = oauth
	return json.Marshal(fields)
}

func decodeConfigObject[T any](data []byte, shape string, known ...string) (decoded T, fields map[string]json.RawMessage, err error) {
	if err := json.Unmarshal(data, &decoded); err != nil {
		return decoded, nil, err
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return decoded, nil, err
	}
	if fields == nil {
		return decoded, nil, fmt.Errorf("%s 必须是对象，不能为 null", shape)
	}
	for _, key := range known {
		delete(fields, key)
	}
	return decoded, fields, nil
}

func encodeConfigObject(known any, extra map[string]json.RawMessage) ([]byte, error) {
	data, err := json.Marshal(known)
	if err != nil {
		return nil, err
	}
	if len(extra) == 0 {
		return data, nil
	}
	fields := make(map[string]json.RawMessage)
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for key, value := range extra {
		if _, exists := fields[key]; !exists {
			fields[key] = value
		}
	}
	return json.Marshal(fields)
}

// NormalizeID 规范 provider ID：去空格、去首尾斜杠。
func NormalizeID(id string) string {
	return strings.Trim(strings.TrimSpace(id), "/")
}

// MergeProviderUpdate 将编辑结果合并到现有 provider，保留未知字段和未重新填写的密钥。
func MergeProviderUpdate(existing, updated ProviderConfig) ProviderConfig {
	updated.Extra = MergeRawFields(existing.Extra, updated.Extra)
	if strings.TrimSpace(updated.APIKey) == "" {
		updated.APIKey = existing.APIKey
	}
	if strings.TrimSpace(updated.OAuth) == "" {
		updated.OAuth = existing.OAuth
	}
	oldModels := make(map[string]ModelConfig, len(existing.Models))
	for _, model := range existing.Models {
		oldModels[model.ID] = model
	}
	for i := range updated.Models {
		if old, ok := oldModels[updated.Models[i].ID]; ok {
			updated.Models[i].Extra = MergeRawFields(old.Extra, updated.Models[i].Extra)
		}
	}
	return updated
}

// MergeRawFields 以更新值覆盖已有未知字段，保留未出现的旧字段。
func MergeRawFields(existing, updated map[string]json.RawMessage) map[string]json.RawMessage {
	if len(existing) == 0 && len(updated) == 0 {
		return nil
	}
	merged := make(map[string]json.RawMessage, len(existing)+len(updated))
	maps.Copy(merged, existing)
	maps.Copy(merged, updated)
	return merged
}

// TemplatePart 是配置值模板的一段：字面文本或变量引用。
type TemplatePart struct {
	Literal  string
	Variable string
}

// ConfigValue 是解析后的配置值：命令或模板。
type ConfigValue struct {
	Command string
	Parts   []TemplatePart
}

// ParseConfigValue 按 Pi 语法解析密钥与请求头取值：前导 ! 为命令，其余为模板。
func ParseConfigValue(text string) ConfigValue {
	if strings.HasPrefix(text, "!") {
		return ConfigValue{Command: strings.TrimPrefix(text, "!")}
	}
	return ConfigValue{Parts: parseTemplateParts(text)}
}

// IsReference 判断配置值是否引用命令或环境变量；仅转义字符时为字面值。
func IsReference(text string) bool {
	value := ParseConfigValue(text)
	if value.Command != "" || strings.HasPrefix(text, "!") {
		return true
	}
	for _, part := range value.Parts {
		if part.Variable != "" {
			return true
		}
	}
	return false
}

func isVarStart(ch byte) bool {
	return ch == '_' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z'
}

func isVarChar(ch byte) bool {
	return isVarStart(ch) || ch >= '0' && ch <= '9'
}

func parseTemplateParts(text string) []TemplatePart {
	var parts []TemplatePart
	literal := func(value string) {
		if value == "" {
			return
		}
		if len(parts) > 0 && parts[len(parts)-1].Variable == "" {
			parts[len(parts)-1].Literal += value
			return
		}
		parts = append(parts, TemplatePart{Literal: value})
	}
	for at := 0; at < len(text); {
		dollar := strings.IndexByte(text[at:], '$')
		if dollar < 0 {
			literal(text[at:])
			break
		}
		dollar += at
		literal(text[at:dollar])
		if dollar+1 < len(text) && (text[dollar+1] == '$' || text[dollar+1] == '!') {
			literal(string(text[dollar+1]))
			at = dollar + 2
			continue
		}
		if dollar+1 < len(text) && text[dollar+1] == '{' {
			end := strings.IndexByte(text[dollar+2:], '}')
			if end < 0 {
				literal("$")
				at = dollar + 1
				continue
			}
			end += dollar + 2
			name := text[dollar+2 : end]
			if isValidVariableName(name) {
				parts = append(parts, TemplatePart{Variable: name})
			} else {
				literal(text[dollar : end+1])
			}
			at = end + 1
			continue
		}
		end := dollar + 1
		if end < len(text) && isVarStart(text[end]) {
			end++
			for end < len(text) && isVarChar(text[end]) {
				end++
			}
			parts = append(parts, TemplatePart{Variable: text[dollar+1 : end]})
			at = end
			continue
		}
		literal("$")
		at = dollar + 1
	}
	return parts
}

func isValidVariableName(name string) bool {
	if name == "" || !isVarStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !isVarChar(name[i]) {
			return false
		}
	}
	return true
}

// ValidProviderName 判断供应商名是否满足 Pi Roam 的 models.json 约束（1–200 字符且无控制字符）。
func ValidProviderName(name string) bool {
	if len(name) == 0 || len([]rune(name)) > 200 {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
