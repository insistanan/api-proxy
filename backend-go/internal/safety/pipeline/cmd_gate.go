package pipeline

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/sensitive"
)

type commandReviewConfig interface {
	GetCommandReviewSnapshot() config.CommandReviewSnapshot
}

// CmdGate 危险命令 AI 闸门：命中危险命令后不直接拦截，而是
//  1. 查会话内完整命令及执行上下文对应的人工决定；
//  2. 查同一命令及审核配置的短期 AI 结论；
//  3. 由代理调用一个大模型渠道二次判断（llmgate）；
//  4. AI 判危险 → 挂起请求等待用户放行（窗口超时即拦截）；
//     AI 判安全 → 立即放行并保留同长度的事后否决窗口；
//     AI 判断失败（无渠道/超时/无法解析）→ 一律拦截（保守默认）。
//
// 旧记录缺少命令身份时不参与放行或拦截；展示用的脱敏片段不能作为授权依据。
type CmdGate struct {
	cfgManager commandReviewConfig
	caller     *llmgate.Caller
	store      *sensitive.GateStore
	recorder   BlockedLogRecorder

	mu      sync.Mutex
	waiters map[int64]chan string

	aiReviewMu  sync.Mutex
	aiReviews   map[gateReviewKey]cachedGateReview
	inflight    map[gateReviewKey]*inflightGateReview
	reviewSlots chan struct{}
	activeSlots chan struct{}
	lifecycleMu sync.Mutex
	lifecycle   context.Context
	stop        context.CancelFunc
	closed      bool
	workers     sync.WaitGroup
}

const (
	maxAIReviewEntries = 1024
	gateReviewTTL      = 5 * time.Minute
	gateStoreTimeout   = 2 * time.Second
	gateModelTimeout   = 10 * time.Second
	maxGateWaiters     = 64
)

// GateVerdict 是闸门对一次命中的最终裁决。
type GateVerdict struct {
	Allow     bool
	BlockType string // 审计类型（dangerous_cmd_ai / dangerous_cmd_allow）
	Reason    string
	AIReview  *sensitive.CommandAIReview
	audited   bool
}

// NewCmdGate 创建闸门。caller / store 为 nil 时闸门不可用（Review 一律拦截）。
func NewCmdGate(cfgManager *config.ConfigManager, caller *llmgate.Caller, store *sensitive.GateStore, recorder BlockedLogRecorder) *CmdGate {
	// 不将空管理器装入非 nil 接口，未装配时仍按闸门未启用处理。
	var settings commandReviewConfig
	if cfgManager != nil {
		settings = cfgManager
	}
	lifecycle, stop := context.WithCancel(context.Background())
	return &CmdGate{
		lifecycle:   lifecycle,
		stop:        stop,
		cfgManager:  settings,
		caller:      caller,
		store:       store,
		recorder:    recorder,
		waiters:     make(map[int64]chan string),
		aiReviews:   make(map[gateReviewKey]cachedGateReview),
		inflight:    make(map[gateReviewKey]*inflightGateReview),
		reviewSlots: make(chan struct{}, 8),
		activeSlots: make(chan struct{}, maxGateWaiters),
	}
}

// gateSettings 返回当前生效的闸门配置（每次实时读取，热重载友好）。
func (g *CmdGate) gateSettings() config.DangerousCmdAIGateConfig {
	if g == nil || g.cfgManager == nil {
		return config.DangerousCmdAIGateConfig{}
	}
	return g.cfgManager.GetCommandReviewSnapshot().Command.AIGate
}

// Enabled 报告当前总开关、危险命令检测与 AI 闸门是否同时启用。
func (g *CmdGate) Enabled() bool {
	if g == nil || g.cfgManager == nil {
		return false
	}
	settings := g.cfgManager.GetCommandReviewSnapshot()
	return settings.SafetyEnabled && settings.Command.Enabled && settings.Command.AIGate.Enabled
}

func (g *CmdGate) enabledForRequest(metadata HookContext) bool {
	if settings := metadata.safetySettings; settings != nil {
		return g != nil && settings.Enabled && settings.DangerousCmd.Enabled && settings.DangerousCmd.AIGate.Enabled
	}
	return g.Enabled()
}

// ChannelOptions 返回审批配置可选的渠道。
func (g *CmdGate) ChannelOptions(ctx context.Context) ([]llmgate.ChannelOption, error) {
	if g == nil || g.caller == nil {
		return nil, fmt.Errorf("命令审批服务未装配")
	}
	options, err := g.caller.ChannelOptions(ctx)
	if err != nil {
		return nil, err
	}
	// 共享池只列一项；审批页仍需识别已保存的旧入口 ID，不误报为不可用。
	selected := g.gateSettings().ChannelID
	if kind, ok := strings.CutPrefix(selected, "builtin-kilo-"); ok && config.SupportsFreeChannels(kind) {
		for i := range options {
			if options[i].Builtin && options[i].SharedKey == "kilo" {
				options[i].ID, options[i].Kind = selected, kind
			}
		}
	}
	return options, nil
}

// waitSeconds 返回用户决定窗口时长。
func (g *CmdGate) waitSeconds() int {
	seconds := g.gateSettings().WaitSeconds
	if seconds <= 0 {
		return config.DefaultAIGateWaitSeconds
	}
	return seconds
}

// Review 对一次危险命令命中做完整裁决。
// 闸门自身的全部失败路径（无渠道、超时、解析失败）都归入"拦截"裁决，
// 调用方不需要也不应该再为闸门做兜底分支。
// onVeto 在 AI 判安全放行后传入：若用户在否决窗口内加黑名单，onVeto 被
// 调用一次（流式链路用它终止当前 SSE 流；非流式传 nil——响应已不可收回）。
func (g *CmdGate) Review(ctx context.Context, metadata HookContext, match sensitive.CommandMatch, onVeto func()) GateVerdict {
	if g == nil {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "闸门不可用"}
	}
	select {
	case g.activeSlots <- struct{}{}:
		defer func() { <-g.activeSlots }()
	case <-ctx.Done():
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "命令审核已取消"}
	default:
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "命令审核并发已达上限，请稍后重试"}
	}
	verdict := g.review(ctx, metadata, match, onVeto)
	verdict.audited = g.audit(metadata, match, verdict)
	return verdict
}

func (g *CmdGate) review(ctx context.Context, metadata HookContext, match sensitive.CommandMatch, onVeto func()) GateVerdict {
	if err := ctx.Err(); err != nil {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "命令审核已取消"}
	}
	if g == nil || !g.enabledForRequest(metadata) || g.caller == nil || g.store == nil {
		// 闸门未启用或基础设施缺失：调用方不会走到这里（接线处先判 Enabled），
		// 兜底返回拦截，绝不静默放行。
		return GateVerdict{Allow: false, BlockType: sensitive.BlockTypeDangerousCmd, Reason: "闸门不可用"}
	}
	if match.Rule == "invalid_tool_arguments" || strings.TrimSpace(match.Command) == "" {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "命令或工具参数不完整"}
	}
	commandHash := sensitive.CommandIdentity(match)
	decision, ok, err := g.latestDecision(ctx, metadata.ConversationID, commandHash)
	if err != nil {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "读取命令授权失败: " + err.Error()}
	}
	if ok {
		if decision.Decision == sensitive.GateDecisionAllow {
			return GateVerdict{Allow: true, BlockType: sensitive.BlockTypeDangerousCmdAllow, Reason: "会话内同命令及执行上下文已获用户放行"}
		}
		return GateVerdict{Allow: false, BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "会话内同命令及执行上下文已被用户拦截"}
	}
	review, aiErr := g.reviewWithCache(ctx, metadata, match)
	if aiErr != nil {
		return GateVerdict{Allow: false, BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "AI 判断不可用，已默认拦截: " + aiErr.Error(), AIReview: &review}
	}
	// AI 调用期间可能有人改变了决定，送出命令前必须再次读取。
	if decision, ok, err := g.latestDecision(ctx, metadata.ConversationID, commandHash); err != nil {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "复查命令授权失败: " + err.Error(), AIReview: &review}
	} else if ok {
		return GateVerdict{Allow: decision.Decision == sensitive.GateDecisionAllow, BlockType: gateDecisionBlockType(decision.Decision), Reason: "审核期间用户已更新该命令的决定", AIReview: &review}
	}
	if review.Verdict == sensitive.GateDecisionAllow {
		// 3a. AI 判安全：立即放行 + 事后否决窗口。
		if err := g.armVetoWindow(ctx, metadata, match, review.Reason, onVeto); err != nil {
			return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "无法建立命令否决窗口: " + err.Error(), AIReview: &review}
		}
		return GateVerdict{Allow: true, BlockType: sensitive.BlockTypeDangerousCmdAllow, Reason: "AI 判定安全: " + review.Reason, AIReview: &review}
	}
	// 3b. AI 判危险：挂起等待用户决定，超时拦截。
	verdict := g.awaitUserDecision(ctx, metadata, match, review.Reason)
	verdict.AIReview = &review
	return verdict
}

func gateDecisionBlockType(decision string) string {
	if decision == sensitive.GateDecisionAllow {
		return sensitive.BlockTypeDangerousCmdAllow
	}
	return sensitive.BlockTypeDangerousCmdAI
}

// latestDecision 只读取该会话内完全相同命令和上下文的决定。
func (g *CmdGate) latestDecision(ctx context.Context, conversationID, commandHash string) (sensitive.GateDecision, bool, error) {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return sensitive.GateDecision{}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, gateStoreTimeout)
	defer cancel()
	return g.store.LatestDecisionForCommand(ctx, conversationID, commandHash)
}

// audit 写闸门审计事件。失败只记日志——审计写入失败不应改变已做出的裁决。
func (g *CmdGate) audit(metadata HookContext, match sensitive.CommandMatch, verdict GateVerdict) bool {
	log.Printf("[Gate-Decision] requestId=%s conversationId=%s rule=%s allow=%t reason=%q",
		metadata.RequestID, metadata.ConversationID, match.Rule, verdict.Allow,
		sensitive.RedactAuditText(codec.RedactSensitivePlaceholdersForLog(verdict.Reason)))
	if g == nil || g.recorder == nil {
		return false
	}
	blockType := verdict.BlockType
	if blockType == "" {
		if verdict.Allow {
			blockType = sensitive.BlockTypeDangerousCmdAllow
		} else {
			blockType = sensitive.BlockTypeDangerousCmdAI
		}
	}
	snippet := fmt.Sprintf("mode=ai_gate source=%s context=%s\n%s\n裁决: %s",
		"assistant", match.Context, match.Command, verdict.Reason)
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	action := sensitive.BlockedLogActionBlocked
	if verdict.Allow {
		action = sensitive.BlockedLogActionAllowed
	}
	_, err := g.recorder.Record(ctx, sensitive.BlockedLog{
		Stage:          sensitive.BlockedLogStageResponse,
		ActualAction:   action,
		APIType:        metadata.APIType,
		BlockType:      blockType,
		RuleName:       match.Rule,
		PromptSnippet:  sensitive.RedactAuditText(snippet),
		Command:        sensitive.RedactAuditText(match.Command),
		CommandHash:    sensitive.CommandIdentity(match),
		ChannelName:    metadata.ChannelName,
		Model:          metadata.Model,
		RequestID:      metadata.RequestID,
		ConversationID: metadata.ConversationID,
		AIReview:       verdict.AIReview,
	})
	if err != nil {
		log.Printf("[Gate-Review] 写入闸门审计事件失败: %v", err)
		return false
	}
	if metadata.ConversationID == "" {
		metadata.eventDeduper.markUnassigned()
	}
	return true
}

func truncateGateSnippet(command string) string {
	return utils.TruncateRunes(command, 120)
}
