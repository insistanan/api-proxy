package insights

import (
	"fmt"
	"strings"
	"unicode"
)

type ModelFamily struct {
	Key         string `json:"key"`
	DisplayName string `json:"displayName"`
	Nickname    string `json:"nickname"`
	Known       bool   `json:"known"`
}

type familyRule struct {
	key, displayName, nickname string
	prefixes                   []string
}

var modelFamilies = []familyRule{
	{"deepseek", "DeepSeek", "大肥鱼", []string{"deepseek"}},
	{"gpt", "GPT", "龙王", []string{"gpt", "chatgpt", "o1", "o3", "o4", "codex"}},
	{"claude", "Claude", "克老师", []string{"claude"}},
	{"gemini", "Gemini", "咕咕嘎嘎", []string{"gemini"}},
	{"qwen", "Qwen", "千问大小姐", []string{"qwen", "qwq"}},
	{"kimi", "Kimi", "小月饼", []string{"kimi", "moonshot"}},
	{"glm", "GLM", "小狐狸", []string{"glm", "chatglm", "zhipu"}},
	{"grok", "Grok", "格格", []string{"grok"}},
	{"doubao", "Doubao", "糖包", []string{"doubao", "seed"}},
	{"minimax", "MiniMax", "小小大大", []string{"minimax", "abab"}},
}

func IdentifyModelFamily(model string) (ModelFamily, error) {
	name := strings.ToLower(strings.TrimSpace(model))
	if index := strings.LastIndex(name, "/"); index >= 0 {
		name = name[index+1:]
	}
	if name == "" {
		return ModelFamily{}, fmt.Errorf("模型名称为空，无法识别成员家族")
	}
	for _, rule := range modelFamilies {
		for _, prefix := range rule.prefixes {
			if strings.HasPrefix(name, prefix) {
				return ModelFamily{Key: rule.key, DisplayName: rule.displayName, Nickname: rule.nickname, Known: true}, nil
			}
		}
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return strings.ContainsRune("-_.:", r) }) {
		if strings.IndexFunc(part, unicode.IsDigit) == -1 {
			return ModelFamily{Key: part, DisplayName: part}, nil
		}
	}
	// 纯版本号等无文字模型仍保留独立身份，避免合并到一个假定的 unknown 成员。
	return ModelFamily{Key: name, DisplayName: name}, nil
}
