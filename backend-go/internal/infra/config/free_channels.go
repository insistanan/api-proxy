package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const FreeChannelPoolID = "builtin-free"
const FreeModelID = "free"
const KiloAutoModelID = "kilo-auto/free"
const KiloChatURL = "https://api.kilo.ai/api/gateway/chat/completions"
const KiloModelsURL = "https://api.kilo.ai/api/gateway/models"

// 免费配置只保存一份；各协议数组仅持久化稳定引用，位置不随其他渠道增删漂移。
type FreeChannelsConfig struct {
	Kilo KiloFreeConfig `json:"kilo"`
}

type KiloFreeConfig struct {
	MaxBranchConcurrency int      `json:"maxBranchConcurrency,omitempty"`
	Enabled              bool     `json:"enabled"`
	Models               []string `json:"models"`
	ManualOrder          bool     `json:"manualOrder,omitempty"`
	SyncedAt             string   `json:"syncedAt,omitempty"`
}

func (k *KiloFreeConfig) UnmarshalJSON(data []byte) error {
	type plain KiloFreeConfig
	decoded := plain{MaxBranchConcurrency: DefaultBranchConcurrency}
	if err := decodeStrictConfigJSON(data, &decoded); err != nil {
		return err
	}
	if err := validateExplicitBranchConcurrency(data); err != nil {
		return err
	}
	*k = KiloFreeConfig(decoded)
	return nil
}

func SupportsFreeChannels(kind string) bool {
	return kind == "messages" || kind == "responses" || kind == "chat" || kind == "gemini"
}

func IsFreeModel(model string) bool { return model == FreeModelID || strings.HasPrefix(model, "free/") }

// MarshalJSON 只落盘引用，避免四份配置互相覆盖或逐渐漂移。
func (u UpstreamConfig) MarshalJSON() ([]byte, error) {
	if u.BuiltinProvider != "" {
		return json.Marshal(struct {
			ID              string `json:"id"`
			BuiltinProvider string `json:"builtinProvider"`
		}{u.ID, u.BuiltinProvider})
	}
	// 删除占位只保留定位渠道所需的身份字段。
	// 条目本身不能删（索引被路由、日志与运行时缓存引用），但 baseUrl、apiKeys、
	// modelMapping 等运行配置对已删除渠道没有意义，还会把密钥长期留在配置里。
	if GetChannelStatus(&u) == ChannelStatusDeleted {
		return json.Marshal(struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Priority int    `json:"priority"`
			Status   string `json:"status"`
		}{u.ID, u.Name, u.Priority, ChannelStatusDeleted})
	}
	type plain UpstreamConfig
	u.MaxBranchConcurrency = u.BranchConcurrencyLimit()
	return json.Marshal(struct {
		plain
		Retired json.RawMessage `json:"compaction,omitempty"`
	}{plain(u), json.RawMessage(u.retiredOptions)})
}

func (cm *ConfigManager) EnsureFreeChannels() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.config.FreeChannels != nil {
		return nil
	}
	candidate := cloneConfig(cm.config)
	candidate.FreeChannels = &FreeChannelsConfig{Kilo: KiloFreeConfig{Enabled: true, Models: []string{"kilo-auto/free"}}}
	return cm.saveConfigLocked(candidate)
}

func (cm *ConfigManager) GetFreeChannels() (FreeChannelsConfig, error) {
	snapshot := cm.readSnapshot()
	if snapshot.config.FreeChannels == nil {
		return FreeChannelsConfig{}, fmt.Errorf("免费分组尚未初始化")
	}
	result := *snapshot.config.FreeChannels
	result.Kilo.Models = slices.Clone(result.Kilo.Models)
	return result, nil
}

// KiloOrderUpdate 携带编辑前的快照，防止旧页面覆盖已刷新或已重排的清单。
type KiloOrderUpdate struct {
	ExpectedModels      []string `json:"expectedModels"`
	ExpectedManualOrder bool     `json:"expectedManualOrder"`
	Models              []string `json:"models"`
	Automatic           bool     `json:"automatic"`
}

func (k *KiloFreeConfig) applyOrder(order KiloOrderUpdate) error {
	if k.ManualOrder != order.ExpectedManualOrder || !slices.Equal(k.Models, order.ExpectedModels) {
		return fmt.Errorf("免费模型清单或顺序已变化，请刷新配置后重试：%w", ErrConfigConflict)
	}
	// 排序接口只能重排已确认免费的模型，不能增删、替换或重复条目。
	if !slices.Equal(slices.Sorted(slices.Values(k.Models)), slices.Sorted(slices.Values(order.Models))) {
		return proxyConfigErrorf("排序必须包含全部免费模型，且每个模型只能出现一次")
	}
	k.ManualOrder = !order.Automatic
	k.Models = slices.Clone(order.Models)
	if order.Automatic {
		slices.Sort(k.Models)
	}
	return nil
}

// UpdateKiloSettings 原子更新四个协议入口共用的免费分组设置。
func (cm *ConfigManager) UpdateKiloSettings(enabled *bool, limit *int, order *KiloOrderUpdate) error {
	if limit != nil {
		if err := validateBranchConcurrency(*limit); err != nil {
			return err
		}
	}
	return cm.updateKilo(func(kilo *KiloFreeConfig) error {
		if enabled != nil {
			kilo.Enabled = *enabled
		}
		if limit != nil {
			kilo.MaxBranchConcurrency = *limit
		}
		if order != nil {
			return kilo.applyOrder(*order)
		}
		return nil
	})
}

// SetKiloModels 在提交时合并最新优先级，避免下载期间的排序被覆盖。
func (cm *ConfigManager) SetKiloModels(models []string, syncedAt string) error {
	return cm.updateKilo(func(kilo *KiloFreeConfig) error {
		next := slices.Clone(models)
		if kilo.ManualOrder {
			// 已排序的模型排在新模型前面。新模型的默认权重为 0，保持目录顺序。
			priority := make(map[string]int, len(kilo.Models))
			for i, model := range kilo.Models {
				priority[model] = len(kilo.Models) - i
			}
			slices.SortStableFunc(next, func(a, b string) int { return priority[b] - priority[a] })
		}
		kilo.Models = next
		kilo.SyncedAt = syncedAt
		return nil
	})
}

func (cm *ConfigManager) updateKilo(update func(*KiloFreeConfig) error) error {
	return cm.mutateConfig(func(candidate *Config) error {
		if candidate.FreeChannels == nil {
			return fmt.Errorf("免费分组尚未初始化")
		}
		return update(&candidate.FreeChannels.Kilo)
	})
}

func materializeFreeChannels(candidate *Config) error {
	for _, kind := range []string{"messages", "responses", "chat", "gemini", "images", "embeddings", "decisions"} {
		cs, err := candidate.channelSetFor(kind)
		if err != nil {
			return err
		}
		for _, up := range *cs.upstreams {
			if up.BuiltinProvider != "" && (candidate.FreeChannels == nil || !SupportsFreeChannels(kind)) {
				return fmt.Errorf("%s 免费渠道缺少共享配置或协议不支持", kind)
			}
		}
	}
	if candidate.FreeChannels == nil {
		return nil
	}
	if candidate.FreeChannels.Kilo.MaxBranchConcurrency == 0 {
		candidate.FreeChannels.Kilo.MaxBranchConcurrency = DefaultBranchConcurrency
	}
	kilo := candidate.FreeChannels.Kilo
	if err := validateBranchConcurrency(kilo.MaxBranchConcurrency); err != nil {
		return fmt.Errorf("免费渠道: %w", err)
	}
	if len(kilo.Models) == 0 {
		return fmt.Errorf("Kilo 免费模型清单不能为空")
	}
	seen := make(map[string]bool)
	mapping := make(map[string][]string, len(kilo.Models))
	for _, model := range kilo.Models {
		if strings.TrimSpace(model) != model || model == "" || strings.ContainsAny(model, "\r\n\t") || seen[model] {
			return fmt.Errorf("Kilo 模型 ID 为空、重复或格式无效")
		}
		seen[model] = true
		mapping["free/"+model] = []string{model}
	}
	// free 是统一入口，模型候选与显式调用映射来自同一份配置快照。
	mapping[FreeModelID] = slices.Clone(kilo.Models)
	for _, kind := range []string{"messages", "responses", "chat", "gemini"} {
		cs, err := candidate.channelSetFor(kind)
		if err != nil {
			return err
		}
		if !poolExists(*cs.pools, FreeChannelPoolID) {
			*cs.pools = append(*cs.pools, ChannelPool{ID: FreeChannelPoolID, Name: "免费分组", ModelMatcher: "free/", Priority: len(*cs.pools) + 1})
		}
		for _, pool := range *cs.pools {
			if pool.ID == FreeChannelPoolID && (pool.Name != "免费分组" || pool.ModelMatcher != "free/") {
				return fmt.Errorf("免费分组的名称和规则不能修改")
			}
		}
		normalized, err := normalizeChannelPools(*cs.pools)
		if err != nil {
			return fmt.Errorf("%s 免费分组初始化失败: %w", kind, err)
		}
		*cs.pools = normalized
		index := -1
		id := "builtin-kilo-" + kind
		for i, up := range *cs.upstreams {
			if up.BuiltinProvider != "" {
				if up.BuiltinProvider != "kilo" || up.ID != id || index >= 0 {
					return fmt.Errorf("%s 免费渠道引用无效或重复", kind)
				}
				index = i
			} else if up.ID == id || up.PoolID == FreeChannelPoolID {
				return fmt.Errorf("普通渠道不能占用内置免费渠道或免费分组")
			}
		}
		status := ChannelStatusDisabled
		if kilo.Enabled {
			status = ChannelStatusActive
		}
		// 空串是匿名凭据槽位，只参与并发、冷却和统计；不落盘、不发送认证头。
		upstream := UpstreamConfig{
			UpstreamIdentity: UpstreamIdentity{
				ID: id, BuiltinProvider: "kilo", Name: "Kilo 免费池", PoolID: FreeChannelPoolID,
				ServiceType: "openai", BaseURL: KiloChatURL, UseFullURL: true,
				APIKeys: []string{""}, Description: "免注册、免 Key；通过 Chat 协议共享给四个入口",
			},
			UpstreamScheduling: UpstreamScheduling{MaxConcurrency: 1, MaxBranchConcurrency: kilo.MaxBranchConcurrency, Priority: 1, Status: status},
			UpstreamModelRouting: UpstreamModelRouting{
				ModelMapping: maps.Clone(mapping), FreeModelManualOrder: kilo.ManualOrder,
			},
			UpstreamReasoning: UpstreamReasoning{DisablePromptCacheKey: true},
		}
		if index < 0 {
			*cs.upstreams = append(*cs.upstreams, upstream)
		} else {
			(*cs.upstreams)[index] = upstream
		}
	}
	return nil
}

func rejectBuiltinChannel(upstreams []UpstreamConfig, index int, expectedID ...string) error {
	if index < 0 || index >= len(upstreams) || GetChannelStatus(&upstreams[index]) == ChannelStatusDeleted {
		return ErrChannelNotFound
	}
	if len(expectedID) > 0 && (expectedID[0] == "" || upstreams[index].ID != expectedID[0]) {
		return ErrChannelIdentityConflict
	}
	if upstreams[index].BuiltinProvider != "" {
		return proxyConfigErrorf("内置免费渠道请通过免费分组管理，修改会同步到所有协议")
	}
	return nil
}

// 校验在共享请求骨架中执行，指定渠道和会话固定也不能绕过免费边界。
func (cm *ConfigManager) ValidateFreeRequest(kind, model string, channelIndex *int) error {
	snapshot := cm.readSnapshot()
	cs, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return err
	}
	if IsFreeModel(model) {
		if !SupportsFreeChannels(kind) || snapshot.config.FreeChannels == nil {
			return fmt.Errorf("该协议未启用免费分组")
		}
		if !snapshot.config.FreeChannels.Kilo.Enabled {
			return fmt.Errorf("Kilo 免费渠道已停用")
		}
		if model != FreeModelID && !slices.Contains(snapshot.config.FreeChannels.Kilo.Models, strings.TrimPrefix(model, "free/")) {
			return fmt.Errorf("未知免费模型，请同步免费模型清单后重试")
		}
	}
	if channelIndex != nil && *channelIndex >= 0 && *channelIndex < len(*cs.upstreams) {
		isBuiltin := (*cs.upstreams)[*channelIndex].BuiltinProvider != ""
		if isBuiltin != IsFreeModel(model) {
			return fmt.Errorf("免费模型必须使用免费分组，不能指定普通渠道；免费渠道仅接受 free 或 free/模型ID")
		}
	}
	return nil
}
