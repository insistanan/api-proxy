package agentflow

import (
	"context"
	"database/sql"
	"strings"
)

// TransientStatus 只认客户端最终返回的临时服务错误，不从模型正文猜测限额或重试意图。
func TransientStatus(status int) bool {
	switch status {
	case 408, 500, 502, 503, 504, 529:
		return true
	}
	return false
}

const (
	recoverDelivery  = "delivery"
	recoverTransient = "transient"
)

// 分类随结束证据写入任务快照。到期时仍须重新核对交付、控制意图和剩余次数。
func classifyRecovery(ctx context.Context, tx *sql.Tx, t *turnRecord, step *Step, transient bool) error {
	step.Recovery = ""
	if t.Failed || t.Delivery != "" || t.Decision != "" || t.Intent != "" || !strings.HasPrefix(t.MessageID, managedMessagePrefix) {
		return nil
	}
	switch {
	case t.EndOutcome == OutcomeFailed && transient:
		step.Recovery = recoverTransient
	case t.EndOutcome == OutcomeSucceeded && t.Reason == "":
		var registered bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM flow_registrations WHERE run_id=? AND turn_id=?)`, t.RunID, t.ID).Scan(&registered); err != nil {
			return err
		}
		if registered {
			step.Recovery = recoverDelivery
		} else {
			t.Reason = "原生轮次已结束，但未登记编排任务，请检查技能与工具权限"
		}
	}
	return nil
}

func (step *Step) recoverable(t *turnRecord) bool {
	switch step.Recovery {
	case recoverDelivery:
		return t.EndOutcome == OutcomeSucceeded && !step.DeliveryReminded
	case recoverTransient:
		return t.EndOutcome == OutcomeFailed
	}
	return false
}

func (step *Step) continuePrompt(source string) string {
	if directClient(step.Client) {
		return "核对上轮结果，复用已有成果，继续未完成的部分；不要重复执行已完成的操作。"
	}
	if source != RunSourceSkill {
		return "继续"
	}
	const start = "【受管任务】先用 agent-orchestration 登记本轮。"
	switch step.Recovery {
	case recoverDelivery:
		return start + "上轮已结束但缺少交付。复用已有成果，只补交实际结果；若尚未完成，说明阻塞原因。不要重复执行已完成的操作。"
	case recoverTransient:
		return start + "上轮因临时服务错误结束。核对现有成果和文件状态，从中断处继续，操作结果不明时先请求决策，不重复执行。"
	default:
		return start + "核对上轮结果，复用已有成果，继续未完成的部分并提交交付；不要重复执行已完成的操作。"
	}
}
