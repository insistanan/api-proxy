package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/safety/sensitive"
)

// awaitUserDecision 等待持久化的最终状态，超时和人工决定由数据库原子裁决。
func (g *CmdGate) awaitUserDecision(ctx context.Context, metadata HookContext, match sensitive.CommandMatch, aiReason string) GateVerdict {
	pending, decisionCh, err := g.createPending(ctx, metadata, match, sensitive.GateDecisionBlock, aiReason, true)
	if err != nil {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "建立命令确认窗口失败: " + err.Error()}
	}
	defer g.unregisterWaiter(pending.ID)
	timer := time.NewTimer(time.Until(pending.ExpiresAt))
	defer timer.Stop()
	status := ""
	select {
	case decision := <-decisionCh:
		if decision == sensitive.GateDecisionAllow {
			status = "allowed"
		} else {
			status = "blocked"
		}
	case <-timer.C:
		resolved, resolveErr := g.resolvePending(pending.ID, "expired")
		if resolveErr != nil {
			return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "读取命令确认结果失败: " + resolveErr.Error()}
		}
		status = resolved.Status
	case <-ctx.Done():
		if _, err := g.resolvePending(pending.ID, "cancelled"); err != nil {
			log.Printf("[Gate-Review] 取消命令确认失败: %v", err)
		}
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "请求已取消，命令未放行"}
	}
	if ctx.Err() != nil {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "请求已取消，命令未放行"}
	}
	if status == "allowed" {
		return GateVerdict{Allow: true, BlockType: sensitive.BlockTypeDangerousCmdAllow, Reason: "AI 判定危险，用户已放行: " + aiReason}
	}
	if status == "expired" {
		return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "AI 判定危险，等待超时已拦截: " + aiReason}
	}
	return GateVerdict{BlockType: sensitive.BlockTypeDangerousCmdAI, Reason: "命令已被拦截: " + aiReason}
}

// createPending 注册监听后回读状态，覆盖用户在 INSERT 和内存注册之间提交决定的窗口。
func (g *CmdGate) createPending(ctx context.Context, metadata HookContext, match sensitive.CommandMatch, verdict, reason string, listen bool) (sensitive.GatePending, <-chan string, error) {
	dbCtx, cancel := context.WithTimeout(ctx, gateStoreTimeout)
	defer cancel()
	pending, err := g.store.RecordPending(dbCtx, sensitive.GatePending{
		ConversationID:   metadata.ConversationID,
		RequestID:        metadata.RequestID,
		APIType:          metadata.APIType,
		Model:            metadata.Model,
		Rule:             match.Rule,
		Command:          sensitive.RedactAuditText(match.Command),
		CommandHash:      sensitive.CommandIdentity(match),
		ToolName:         match.ToolName,
		ExecutionContext: sensitive.RedactAuditText(match.ExecutionContext),
		Source:           match.Context,
		AIVerdict:        verdict,
		AIReason:         sensitive.RedactAuditText(reason),
		ExpiresAt:        time.Now().UTC().Add(time.Duration(g.waitSeconds()) * time.Second),
	})
	if err != nil || !listen {
		return pending, nil, err
	}
	g.mu.Lock()
	if len(g.waiters) >= maxGateWaiters {
		g.mu.Unlock()
		if _, resolveErr := g.resolvePending(pending.ID, "cancelled"); resolveErr != nil {
			return pending, nil, fmt.Errorf("命令确认并发已满，结束记录失败: %w", resolveErr)
		}
		return pending, nil, fmt.Errorf("命令确认并发已达 %d 个上限", maxGateWaiters)
	}
	ch := make(chan string, 1)
	g.waiters[pending.ID] = ch
	g.mu.Unlock()
	current, err := g.store.GetPending(dbCtx, pending.ID)
	if err != nil {
		g.unregisterWaiter(pending.ID)
		return pending, nil, err
	}
	switch current.Status {
	case "allowed":
		g.notifyWaiter(pending.ID, sensitive.GateDecisionAllow)
	case "blocked":
		g.notifyWaiter(pending.ID, sensitive.GateDecisionBlock)
	case "expired", "cancelled":
		g.notifyWaiter(pending.ID, current.Status)
	}
	return current, ch, nil
}

// armVetoWindow 的监听与原请求共同结束；非流式只保留供后续同命令生效的记录。
func (g *CmdGate) armVetoWindow(ctx context.Context, metadata HookContext, match sensitive.CommandMatch, aiReason string, onVeto func()) error {
	ctx, finish, err := g.beginTask(ctx)
	if err != nil {
		return err
	}
	dispatched := false
	defer func() {
		if !dispatched {
			finish()
		}
	}()
	pending, decisionCh, err := g.createPending(ctx, metadata, match, sensitive.GateDecisionAllow, aiReason, onVeto != nil)
	if err != nil {
		return err
	}
	if pending.Status != "waiting" {
		g.unregisterWaiter(pending.ID)
		if pending.Status == "allowed" {
			return nil
		}
		if pending.Status == "blocked" && onVeto != nil {
			onVeto()
		}
		return fmt.Errorf("命令否决窗口已结束（%s）", pending.Status)
	}
	if onVeto == nil {
		return nil
	}
	dispatched = true
	go func() {
		defer finish()
		timer := time.NewTimer(time.Until(pending.ExpiresAt))
		defer timer.Stop()
		defer g.unregisterWaiter(pending.ID)
		status := "expired"
		select {
		case decision := <-decisionCh:
			if decision == sensitive.GateDecisionBlock && ctx.Err() == nil {
				onVeto()
			}
			return
		case <-ctx.Done():
			status = "cancelled"
		case <-timer.C:
		}
		// 先释放内存监听，再做有时限的数据库清理。
		g.unregisterWaiter(pending.ID)
		resolved, err := g.resolvePending(pending.ID, status)
		if err != nil {
			log.Printf("[Gate-Veto] 结束否决窗口失败: %v", err)
			return
		}
		if resolved.Status == "blocked" && ctx.Err() == nil {
			onVeto()
		}
	}()
	return nil
}

// Decide 在一个事务中保存决定及命令名单，提交成功之后通知请求。
func (g *CmdGate) Decide(pendingID int64, decision string) (sensitive.GatePending, bool, error) {
	if g == nil || g.store == nil {
		return sensitive.GatePending{}, false, fmt.Errorf("闸门存储不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	pending, resolved, err := g.store.DecidePending(ctx, pendingID, decision)
	if err != nil {
		if err == sensitive.ErrGatePendingNotFound {
			return sensitive.GatePending{}, false, nil
		}
		return sensitive.GatePending{}, false, err
	}
	for _, id := range resolved {
		g.notifyWaiter(id, strings.ToLower(strings.TrimSpace(decision)))
	}
	return pending, true, nil
}

// ListPending 返回等待中的待确认记录（管理 API 入口）。
func (g *CmdGate) ListPending() ([]sensitive.GatePending, error) {
	if g == nil || g.store == nil {
		return nil, fmt.Errorf("闸门存储不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	return g.store.ListWaiting(ctx)
}

// ListDecisions 返回会话内各命令的名单决定（管理 API 入口）。
func (g *CmdGate) ListDecisions() ([]sensitive.GateDecision, error) {
	if g == nil || g.store == nil {
		return nil, fmt.Errorf("闸门存储不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	return g.store.ListDecisions(ctx)
}

// RemoveDecisions 解除会话名单（管理 API 入口），同时失效该会话的
// AI 审查去重缓存——名单解除后下一条危险命令应重新走完整审查。
func (g *CmdGate) RemoveDecisions(conversationID string, commandHashes ...string) (int64, error) {
	if g == nil || g.store == nil {
		return 0, fmt.Errorf("闸门存储不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	removed, err := g.store.RemoveDecisionsForConversation(ctx, conversationID, commandHashes...)
	if err == nil {
		g.RemoveAIReview(conversationID)
	}
	return removed, err
}

// AddDecision 的命令身份必须来自原始审查记录，不能由展示片段反推。
func (g *CmdGate) AddDecision(conversationID, decision, rule, command string, commandHashes ...string) (sensitive.GateDecision, error) {
	if g == nil || g.store == nil {
		return sensitive.GateDecision{}, fmt.Errorf("闸门存储不可用")
	}
	if len(commandHashes) != 1 {
		return sensitive.GateDecision{}, fmt.Errorf("%w: 名单决定缺少完整命令及执行上下文的身份", sensitive.ErrGateInvalidInput)
	}
	hash := strings.ToLower(strings.TrimSpace(commandHashes[0]))
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != sha256.Size {
		return sensitive.GateDecision{}, fmt.Errorf("%w: 无效的命令身份，请重新审核该命令", sensitive.ErrGateInvalidInput)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	entry, resolved, err := g.store.AddDecision(ctx, sensitive.GateDecision{
		ConversationID: strings.TrimSpace(conversationID),
		Decision:       decision,
		Rule:           strings.TrimSpace(rule),
		CommandSnippet: truncateGateSnippet(sensitive.RedactAuditText(command)),
		CommandHash:    hash,
	})
	if err != nil {
		return sensitive.GateDecision{}, err
	}
	for _, id := range resolved {
		g.notifyWaiter(id, entry.Decision)
	}
	return entry, nil
}

func (g *CmdGate) unregisterWaiter(pendingID int64) {
	g.mu.Lock()
	delete(g.waiters, pendingID)
	g.mu.Unlock()
}

func (g *CmdGate) notifyWaiter(pendingID int64, decision string) {
	g.mu.Lock()
	ch := g.waiters[pendingID]
	g.mu.Unlock()
	if ch != nil {
		select {
		case ch <- decision:
		default:
		}
	}
}

// resolvePending 尽力迁移 pending 状态；竞争失败（用户先一步决定）是正常路径。
func (g *CmdGate) resolvePending(pendingID int64, status string) (sensitive.GatePending, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gateStoreTimeout)
	defer cancel()
	pending, err := g.store.ResolvePending(ctx, pendingID, status)
	if err == sensitive.ErrGatePendingNotFound {
		return g.store.GetPending(ctx, pendingID)
	}
	return pending, err
}
