package insights

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"insistanan/api-proxy/internal/infra/config"
)

// MemberRouting 是人工覆盖；空字段保留历史模型与自动路由，不随素材同步更新。
type MemberRouting struct {
	Protocol  string `json:"protocol"`
	PoolID    string `json:"poolId"`
	ChannelID string `json:"channelId"`
	Model     string `json:"model"`
}

func (r *MemberRouting) normalize() error {
	r.Protocol = strings.TrimSpace(r.Protocol)
	r.PoolID = strings.TrimSpace(r.PoolID)
	r.ChannelID = strings.TrimSpace(r.ChannelID)
	r.Model = strings.TrimSpace(r.Model)
	if r.Protocol != "" && !textKind(r.Protocol) {
		return fmt.Errorf("%w: 成员仅支持 Messages、Responses、Chat、Gemini 协议", ErrInvalidInput)
	}
	if (r.PoolID != "" || r.ChannelID != "") && r.Protocol == "" {
		return fmt.Errorf("%w: 指定分组或渠道时必须选择协议", ErrInvalidInput)
	}
	for _, value := range []string{r.PoolID, r.ChannelID, r.Model} {
		if utf8.RuneCountInString(value) > 256 || strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("%w: 成员路由字段过长或包含无效字符", ErrInvalidInput)
		}
	}
	return nil
}

// Validate 保存与调用前都检查稳定身份，已删除的目标不能悄悄退回自动路由。
func (r *MemberRouting) Validate(manager *config.ConfigManager) error {
	if err := r.normalize(); err != nil {
		return err
	}
	if r.Protocol == "" {
		return nil
	}
	if r.PoolID != "" {
		found := false
		for _, pool := range manager.GetChannelPools(r.Protocol) {
			if pool.ID == r.PoolID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: 指定分组 %q 不存在", ErrInvalidInput, r.PoolID)
		}
	}
	if r.ChannelID == "" {
		return nil
	}
	channels, _, err := manager.GetChannelConfig(r.Protocol)
	if err != nil {
		return err
	}
	for _, channel := range channels {
		if channel.ID != r.ChannelID {
			continue
		}
		if r.PoolID != "" && channel.PoolID != r.PoolID {
			return fmt.Errorf("%w: 指定渠道不属于所选分组", ErrInvalidInput)
		}
		if channel.Status != config.ChannelStatusActive || !channel.HasEnabledConnections() {
			return fmt.Errorf("%w: 指定渠道已停用或没有可用 Key", ErrInvalidInput)
		}
		return nil
	}
	return fmt.Errorf("%w: 指定渠道不存在或不属于所选协议", ErrInvalidInput)
}

func (m Member) textRequest(request TextRequest) TextRequest {
	request.Model = m.TopModel
	request.Routing = m.Routing
	return request
}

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
