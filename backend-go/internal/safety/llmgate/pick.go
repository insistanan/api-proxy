// Package llmgate 为代理内部功能（危险命令 AI 闸门、技能翻译）提供
// "选一个大模型渠道并发一段提示词" 的通用调用能力。
//
// 与 visionlayer（图片理解旁路）同形但不同域：
// 两者都做"代理自己发起上游请求"，但 vision 耦合图片语义与 VisionCapable
// 过滤；llmgate 只关心文本提示词的进出与渠道健康，
// 不引入任何业务判断。上游失败重试判定复用 upstreamreq.ClassifyUpstreamStatus +
// 响应体谓词（两层判断，唯一出处），不自行只看状态码。
package llmgate

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

// 渠道挑选顺序：messages → responses → chat → gemini。
// images 不参与（生成图片，不是文本对话）。
var preferredKinds = []scheduler.ChannelKind{
	scheduler.ChannelKindMessages,
	scheduler.ChannelKindResponses,
	scheduler.ChannelKindChat,
	scheduler.ChannelKindGemini,
}

// ChannelOption 只返回审批设置所需的公开字段，不向页面暴露渠道密钥。
type ChannelOption struct {
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Builtin      bool     `json:"builtin"`
	SharedKey    string   `json:"sharedKey"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	PoolID       string   `json:"poolId"`
	PoolName     string   `json:"poolName"`
	DefaultModel string   `json:"defaultModel"`
	Models       []string `json:"models"`
}

// ChannelOptions 独立列出审批候选，避免受助手所选模型或助手配置影响。
// 没有默认模型的渠道仍可列出，由审批页显式指定模型；探测许可立即中性释放。
func (c *Caller) ChannelOptions(ctx context.Context) ([]ChannelOption, error) {
	return c.channelOptions(ctx, false)
}

// TextChannelOptions 保留四种文本入口各自的身份，供协议、分组联动选择。
func (c *Caller) TextChannelOptions(ctx context.Context) ([]ChannelOption, error) {
	return c.channelOptions(ctx, true)
}

func (c *Caller) channelOptions(ctx context.Context, textOnly bool) ([]ChannelOption, error) {
	if c == nil || c.CfgManager == nil {
		return nil, fmt.Errorf("审批调用器未初始化")
	}
	cfg := c.CfgManager.GetConfig()
	groups := []struct {
		kind      scheduler.ChannelKind
		upstreams []config.UpstreamConfig
	}{
		{scheduler.ChannelKindMessages, cfg.Upstream},
		{scheduler.ChannelKindResponses, cfg.ResponsesUpstream},
		{scheduler.ChannelKindChat, cfg.ChatUpstream},
		{scheduler.ChannelKindGemini, cfg.GeminiUpstream},
		{scheduler.ChannelKindDecisions, cfg.DecisionsUpstream},
	}
	options := make([]ChannelOption, 0)
	shared := make(map[string]bool)
	for _, group := range groups {
		if textOnly && group.kind == scheduler.ChannelKindDecisions {
			continue
		}
		for index := range group.upstreams {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			upstream := &group.upstreams[index]
			if strings.TrimSpace(upstream.ID) == "" {
				continue
			}
			selected, err := checkChannelAvailable(c.ChannelScheduler, group.kind, upstream, index)
			if err != nil || selected == nil {
				continue // 停用、无密钥或暂不可用的渠道不作为审批候选。
			}
			if selected.Permit != nil {
				selected.Permit.Release()
			}
			sharedKey := ""
			if upstream.BuiltinProvider == "kilo" {
				sharedKey = "kilo"
				if shared[sharedKey] && !textOnly {
					continue
				}
				shared[sharedKey] = true
			}
			modelIDs := config.ConfiguredModelOptions(upstream)
			defaultModel := upstream.DefaultModel
			if textOnly {
				modelIDs = actualModelOptions(upstream)
				if upstream.BuiltinProvider != "" {
					defaultModel = config.FreeModelID
				}
			}
			poolName := upstream.PoolID
			for _, pool := range c.CfgManager.GetChannelPools(string(group.kind)) {
				if pool.ID == upstream.PoolID {
					poolName = pool.Name
					break
				}
			}
			options = append(options, ChannelOption{Kind: string(group.kind), Status: config.GetChannelStatus(upstream), Builtin: upstream.BuiltinProvider != "", SharedKey: sharedKey, ID: upstream.ID, Name: upstream.Name, PoolID: upstream.PoolID, PoolName: poolName, DefaultModel: defaultModel, Models: modelIDs})
		}
	}
	return options, nil
}

func actualModelOptions(upstream *config.UpstreamConfig) []string {
	models := make(map[string]bool)
	if upstream.DefaultModel != "" {
		models[upstream.DefaultModel] = true
	}
	for source, targets := range upstream.ModelMapping {
		if upstream.BuiltinProvider != "" {
			models[source] = true
			continue
		}
		for _, target := range targets {
			if target != "" {
				models[target] = true
			}
		}
	}
	options := make([]string, 0, len(models))
	for model := range models {
		options = append(options, model)
	}
	sort.Strings(options)
	return options
}

// SelectedChannel 描述一次内部调用选中的渠道。
type SelectedChannel struct {
	Kind         scheduler.ChannelKind
	Upstream     *config.UpstreamConfig
	ChannelIndex int
	// Permit 是本次选择取得的调度器许可：持有 in-flight 预留与
	// 可能的半开探测名额。调用方在整个内部调用（含全部重试）结束后必须
	// RecordHealth + Release；仅探测可用性时应立即 Release（中性释放名额）。
	// 可能为 nil（直查路径不经过选渠编排，无许可）。
	Permit *scheduler.ChannelPermit
}

// PickChannel 挑选一个可用的内部调用渠道。
// channelID 非空时只认该稳定 ID（不存在或当前不可用即返回错误，不回退——
// 显式指定代表用户意图）。
// channelID 为空且 model 非空时，按 messages → responses → chat → gemini 顺序
// 复用主链路编排选渠（scheduler.SelectChannel：分组匹配 → 优先级 → 熔断/健康
// 过滤 → 兜底分组与组内降级）——model 即请求的模型 ID（分组匹配词）。
// channelID 与 model 均空（内部调用自动模式）时**不走分组路由**：主链路的
// 空模型语义只进兜底分组，挂在命名分组的渠道会被整体跳过——与内部调用
// "按四协议优先级找一个能用渠道"的意图不符（用户场景：messages 池渠道全部
// 挂在命名分组，自动模式却降级到 chat）。改为按 messages → responses →
// chat → gemini × 配置顺序全池扫描，取第一个"可用 + 能解析出模型"的渠道。
// failedChannels 按 kind 排除已失败的渠道（自动模式换渠道重试用）；nil 不排除。
func PickChannel(ctx context.Context, cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, channelID string, model string, failedChannels map[scheduler.ChannelKind]map[int]bool) (*SelectedChannel, error) {
	return pickChannelForProtocol(ctx, cfgManager, channelScheduler, channelID, model, failedChannels, "")
}

func protocolKinds(protocol string) ([]scheduler.ChannelKind, error) {
	switch protocol {
	case "", "chat":
		return preferredKinds, nil
	case "decisions", "systemone":
		return []scheduler.ChannelKind{scheduler.ChannelKindDecisions}, nil
	default:
		return nil, fmt.Errorf("内部调用协议无效: %q", protocol)
	}
}

func pickChannelForProtocol(ctx context.Context, cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, channelID, model string, failedChannels map[scheduler.ChannelKind]map[int]bool, protocol string) (*SelectedChannel, error) {
	if cfgManager == nil {
		return nil, fmt.Errorf("内部调用未绑定配置管理器")
	}
	kinds, err := protocolKinds(protocol)
	if err != nil {
		return nil, err
	}
	return pickChannelForKinds(ctx, cfgManager, channelScheduler, channelID, model, failedChannels, kinds)
}

func pickChannelForKinds(ctx context.Context, cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, channelID, model string, failedChannels map[scheduler.ChannelKind]map[int]bool, kinds []scheduler.ChannelKind) (*SelectedChannel, error) {
	return pickChannelForScope(ctx, cfgManager, channelScheduler, channelID, model, failedChannels, kinds, "")
}

func pickChannelForScope(ctx context.Context, cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, channelID, model string, failedChannels map[scheduler.ChannelKind]map[int]bool, kinds []scheduler.ChannelKind, poolID string) (*SelectedChannel, error) {
	channelID = strings.TrimSpace(channelID)
	model = strings.TrimSpace(model)
	if channelID != "" {
		selected, err := pickByID(cfgManager, channelScheduler, channelID, model, kinds)
		if err == nil && poolID != "" && selected.Upstream.PoolID != poolID {
			if selected.Permit != nil {
				selected.Permit.Release()
			}
			return nil, fmt.Errorf("指定渠道不属于分组 %q", poolID)
		}
		return selected, err
	}
	if channelScheduler != nil && model != "" {
		return pickByOrchestration(ctx, channelScheduler, model, failedChannels, kinds, poolID)
	}
	if poolID != "" {
		return nil, fmt.Errorf("指定分组选渠需要调度器和模型")
	}
	for _, kind := range kinds {
		var kindFailed map[int]bool
		if failedChannels != nil {
			kindFailed = failedChannels[kind]
		}
		selected, err := firstAvailableChannel(cfgManager, channelScheduler, kind, "", model, kindFailed)
		if err != nil || selected != nil {
			return selected, err
		}
	}
	return nil, fmt.Errorf("没有可用的内部调用渠道（候选协议: %v）", kinds)
}

// pickByOrchestration 按四协议优先级复用主链路编排选渠。
// SelectChannel 自带分组匹配、优先级顺序、熔断与健康过滤、兜底分组与组内
// 降级（ExcludeFromConversation 的公用图片理解渠道天然被排除），这里只负责
// 跨协议的优先级与失败聚合，以及内部调用特有的"模型可解析"过滤：
// 主链路允许空模型选中无 DefaultModel 的渠道（由请求阶段处理），
// 但内部调用必须发出一个具体模型，解析不出模型的渠道直接排除重选。
// 注意：SelectChannel 在渠道处于熔断半开（HalfOpen）时可能占用唯一的探测
// 名额（AllowChannelByCircuit → circuit.Allow），该名额必须由调用方在本次
// 内部调用结束时以 Circuit 记账（Success/Failure/Neutral）释放——真实调用
// 见 Caller.callOnChannel，探测见 Caller.PreviewChannel；漏记会把渠道卡死在
// HalfOpen，表现为"状态栏显示该渠道、实际请求却选不中它"。
func pickByOrchestration(ctx context.Context, channelScheduler *scheduler.ChannelScheduler, model string, failedChannels map[scheduler.ChannelKind]map[int]bool, kinds []scheduler.ChannelKind, poolID string) (*SelectedChannel, error) {
	var lastErr error
	for _, kind := range kinds {
		// 组内排除集：入参 failedChannels（跨渠道重试）+ 本轮模型过滤排除，
		// SelectChannel 按 failedChannels 语义自然推进到下一渠道。
		excluded := make(map[int]bool)
		if failedChannels != nil {
			for index := range failedChannels[kind] {
				excluded[index] = true
			}
		}
		for {
			var result *scheduler.SelectionResult
			var err error
			if poolID != "" {
				result, err = channelScheduler.SelectChannelInPool(ctx, excluded, kind, model, poolID)
			} else {
				result, err = channelScheduler.SelectChannel(ctx, "", excluded, kind, model)
			}
			if err != nil {
				lastErr = err
				break
			}
			if result == nil || result.Upstream == nil {
				break
			}
			if canResolveInternalModel(model, result.Upstream) {
				return &SelectedChannel{
					Kind:         kind,
					Upstream:     result.Upstream.Clone(),
					ChannelIndex: result.ChannelIndex,
					Permit:       result.Permit,
				}, nil
			}
			// 该渠道解析不出模型（无 DefaultModel 且映射不命中），调用必然
			// 失败：释放本次选渠占用的许可（in-flight 预留 + 探测名额），
			// 排除后重选。
			if result.Permit != nil {
				result.Permit.Release()
			}
			result.Permit = nil
			excluded[result.ChannelIndex] = true
		}
	}
	if lastErr != nil {
		return nil, fmt.Errorf("内部调用编排选渠失败（候选协议: %v）: %w", kinds, lastErr)
	}
	return nil, fmt.Errorf("没有可用的内部调用渠道（候选协议: %v）", kinds)
}

// canResolveInternalModel 判断渠道能否为内部调用解析出非空模型，口径与
// callOnChannel 完全一致（共用 internalCallModel），避免"选择器列出了渠道、
// 实际调用却解析不出模型"的不一致。
func canResolveInternalModel(model string, upstream *config.UpstreamConfig) bool {
	_, ok := internalCallModel(model, upstream)
	return ok
}

// internalCallModel 解析内部调用（AI 闸门 / 技能翻译）实际发给上游的具体模型，
// 返回 (具体模型, 是否可解析)。解析优先级：
//  1. 渠道 DefaultModel：显式默认，最权威，任何模式都用它；
//  2. 调用方传入 model 非空：按渠道映射 / 透传解析（ResolveUpstreamModel）；
//  3. model 为空（自动模式）且渠道配了 "*" 兜底映射：取 "*" 目标；
//  4. model 为空且渠道只有具体映射键：取"按源模型名排序后第一个键"的目标模型，
//     让只配了具体映射、没有默认模型的透传渠道在自动模式下也可用；
//  5. 纯透传（无 DefaultModel、无任何映射）渠道没有可发送的具体模型，返回
//     false——不静默编造模型名，交由上层显式跳过 / 报错。
func internalCallModel(model string, upstream *config.UpstreamConfig) (string, bool) {
	if upstream == nil {
		return "", false
	}
	if upstream.BuiltinProvider != "" {
		// 内部助手也只能显式请求清单内的免费别名，不能自动选中或透传未知模型。
		targets, exists := upstream.ModelMapping[model]
		if !exists || len(targets) != 1 {
			return "", false
		}
		return targets[0], true
	}
	if dm := strings.TrimSpace(upstream.DefaultModel); dm != "" {
		return dm, true
	}
	model = strings.TrimSpace(model)
	if model != "" {
		if resolved := strings.TrimSpace(config.ResolveUpstreamModel(model, upstream)); resolved != "" {
			return resolved, true
		}
		return "", false
	}
	// 自动模式（空模型）：先看 "*" 兜底映射。
	if targets, ok := upstream.ModelMapping["*"]; ok && len(targets) > 0 {
		if t := strings.TrimSpace(targets[0]); t != "" {
			return t, true
		}
	}
	// 再看具体映射键（按源模型名排序保证跨进程 / 跨次调用确定性）。
	if len(upstream.ModelMapping) > 0 {
		keys := make([]string, 0, len(upstream.ModelMapping))
		for key := range upstream.ModelMapping {
			if key == "*" {
				continue
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			targets := upstream.ModelMapping[key]
			if len(targets) == 0 {
				continue
			}
			if t := strings.TrimSpace(targets[0]); t != "" {
				return t, true
			}
		}
	}
	return "", false
}

// pickByID 按稳定渠道 ID 选渠。同 canResolveInternalModel 口径：解析不出
// 模型的渠道（无 DefaultModel 且映射不命中）显式报错，不静默换渠道。
func pickByID(cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, channelID string, model string, kinds []scheduler.ChannelKind) (*SelectedChannel, error) {
	for _, kind := range kinds {
		selected, err := firstAvailableChannel(cfgManager, channelScheduler, kind, channelID, model, nil)
		if err != nil || selected != nil {
			return selected, err
		}
	}
	return nil, fmt.Errorf("内部调用渠道 %q 不存在或与所选协议不匹配（候选协议: %v）", channelID, kinds)
}

// firstAvailableChannel 在单个 kind 的渠道切片中按配置顺序找可用渠道。
// channelID 非空时只匹配该 ID；匹配到但不可用时返回错误（显式指定不静默跳过）。
// channelID 为空时（自动模式全池扫描）：跳过 failedChannels 排除的渠道与
// 解析不出模型的渠道，按配置顺序取第一个可用渠道；本 kind 无可用渠道时
// 返回 (nil, nil)，由调用方继续尝试下一个 kind。
func firstAvailableChannel(cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, kind scheduler.ChannelKind, channelID, model string, failedChannels map[int]bool) (*SelectedChannel, error) {
	cfg := cfgManager.GetConfig()
	var upstreams []config.UpstreamConfig
	switch kind {
	case scheduler.ChannelKindMessages:
		upstreams = cfg.Upstream
	case scheduler.ChannelKindResponses:
		upstreams = cfg.ResponsesUpstream
	case scheduler.ChannelKindChat:
		upstreams = cfg.ChatUpstream
	case scheduler.ChannelKindGemini:
		upstreams = cfg.GeminiUpstream
	case scheduler.ChannelKindDecisions:
		upstreams = cfg.DecisionsUpstream
	default:
		return nil, fmt.Errorf("内部调用不支持渠道类型 %s", kind)
	}
	for index := range upstreams {
		upstream := &upstreams[index]
		if channelID != "" && upstream.ID != channelID {
			continue
		}
		if channelID == "" && failedChannels != nil && failedChannels[index] {
			continue
		}
		if err := cfgManager.ValidateFreeRequest(string(kind), model, &index); err != nil {
			if channelID != "" {
				return nil, err
			}
			continue
		}
		// 纯配置过滤必须先于消耗半开探测名额的可用性检查。
		if !canResolveInternalModel(model, upstream) {
			if channelID != "" {
				return nil, fmt.Errorf("内部调用渠道 %q 解析不出模型（请配置默认模型或模型映射）", upstream.Name)
			}
			continue
		}
		selected, unavailable := checkChannelAvailable(channelScheduler, kind, upstream, index)
		if selected != nil {
			return selected, nil
		}
		// 显式指定时，匹配到 ID 但不可用要立刻报错，不能静默跳到别的 kind。
		if channelID != "" {
			return nil, unavailable
		}
	}
	return nil, nil
}

// checkChannelAvailable 校验渠道可用性（启用 + 有 Key + 健康 + 未熔断）。
// 可用返回选中结果；不可用返回原因。
// 熔断放行走 CircuitAllow（消耗式），渠道处于半开（HalfOpen）时占用唯一
// 探测名额并封装为许可句柄（持有取得时的状态代次）——调用方必须在调用
// 结束/探测结束时以许可 RecordHealth + Release 释放（真实调用按结果记账，
// 探测恒中性释放）。
func checkChannelAvailable(channelScheduler *scheduler.ChannelScheduler, kind scheduler.ChannelKind, upstream *config.UpstreamConfig, index int) (*SelectedChannel, error) {
	if config.GetChannelStatus(upstream) != config.ChannelStatusActive {
		return nil, fmt.Errorf("渠道 %q 未启用", upstream.Name)
	}
	if !upstream.HasEnabledConnections() {
		return nil, fmt.Errorf("渠道 %q 没有可用的 API Key", upstream.Name)
	}
	if channelScheduler != nil {
		circuitResult := channelScheduler.CircuitAllow(kind, index, upstream.Name)
		if !circuitResult.Allowed {
			return nil, fmt.Errorf("渠道 %q 当前处于熔断状态", upstream.Name)
		}
		metricsManager := channelScheduler.MetricsManager(kind)
		if metricsManager != nil && !metricsManager.IsChannelHealthyWithKeys(upstream.GetEffectiveBaseURL(), upstream.GetEnabledAPIKeys(), index) {
			if circuitResult.Probe {
				channelScheduler.RecordCircuitNeutral(kind, index)
			}
			return nil, fmt.Errorf("渠道 %q 当前不健康", upstream.Name)
		}
		selected := &SelectedChannel{Kind: kind, Upstream: upstream.Clone(), ChannelIndex: index}
		if circuitResult.Probe {
			selected.Permit = channelScheduler.NewCircuitProbePermit(kind, index, circuitResult.Generation)
		}
		return selected, nil
	}
	return &SelectedChannel{Kind: kind, Upstream: upstream.Clone(), ChannelIndex: index}, nil
}
