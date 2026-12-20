package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// 最后一版 v2 结构。只读检查使用旧列名，归档结果不带旧调度表。
var v2Columns = map[string]string{
	"flow_runtime":          "version,imported",
	"flow_jobs":             "run_id,state,wake_at",
	"flow_turns":            "id,run_id,node_id,session_id,message_id,phase,intent,report,detail,progress,reason,dirty",
	"flow_turn_boundaries":  "turn_id,previous_idle,end_idle,recall_requested,delivery_confirmed",
	"flow_control_attempts": "turn_id,revision",
	"flow_joins":            "id,payload,expires,error",
}

func validateV2Layout(ctx context.Context, tx *sql.Tx) error {
	objects, err := schemaObjects(ctx, tx)
	if err != nil {
		return err
	}
	aux := map[string]string{
		"agent_flow_runs_order": "index", "agent_flow_events_run": "index", "flow_wake": "index",
		"flow_by_run": "index", "flow_by_message": "index", "flow_dirty": "index", "flow_live_session": "index",
		"remember_flow_delete": "trigger", "remember_run_delete": "trigger",
	}
	if len(objects) != len(archiveColumns)+len(v2Columns)+len(aux) {
		return errors.New("编排副本的表、索引或触发器数量与 v2 不符")
	}
	for _, obj := range objects {
		if obj.kind != "table" {
			if aux[obj.name] != obj.kind {
				return errors.New("编排副本包含未识别的结构")
			}
			continue
		}
		want := archiveColumns[obj.name]
		if want == "" {
			want = v2Columns[obj.name]
		}
		if want == "" || !strings.HasPrefix(obj.definition, "CREATE TABLE ") {
			return errors.New("编排副本包含未识别的数据表")
		}
		var columns string
		if err := tx.QueryRowContext(ctx, `SELECT group_concat(name,',') FROM (SELECT name FROM pragma_table_xinfo(?) ORDER BY cid)`, obj.name).Scan(&columns); err != nil {
			return err
		}
		if columns != want {
			return fmt.Errorf("旧表 %s 的字段不符合已知 v2 结构", obj.name)
		}
	}
	return nil
}

func validateV2Snapshot(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version != 1 {
		return fmt.Errorf("不支持的编排基础库版本 %d", version)
	}
	if err := validateV2Layout(ctx, tx); err != nil {
		return err
	}
	var integrity string
	if err := tx.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("编排副本未通过 SQLite 完整性检查")
	}
	for _, check := range []struct{ reason, query string }{
		{"运行库版本不是唯一的 v2 或旧导入未完成", `SELECT count(*)<>1 OR count(*) FILTER (WHERE version=2 AND imported=1)<>1 FROM flow_runtime`},
		{"存在断开的外键关联", `SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)`},
		{"仍有旧版接入请求", `SELECT EXISTS(SELECT 1 FROM flow_joins)`},
		{"存在未结算运行", `SELECT EXISTS(SELECT 1 FROM agent_flow_runs WHERE completed_at<=0 OR status NOT IN ('completed','failed','cancelled'))`},
		{"仍有调度或无法读取的计划", `SELECT EXISTS(SELECT 1 FROM flow_jobs WHERE wake_at<>0 OR NOT json_valid(state))`},
		{"仍有待处理反馈、在途或未知轮次", `SELECT EXISTS(SELECT 1 FROM flow_turns WHERE dirty<>0 OR phase NOT IN ('unsent','succeeded','failed','interrupted','superseded'))`},
		{"存在投递或结束证据不完整的轮次", `SELECT EXISTS(SELECT 1 FROM flow_turns t LEFT JOIN flow_turn_boundaries b ON b.turn_id=t.id
			WHERE (t.phase='unsent' AND (t.report<>'' OR t.progress<>'' OR b.delivery_confirmed<>0 OR b.end_idle<>''))
			OR (t.phase<>'unsent' AND (t.session_id='' OR t.message_id='' OR b.turn_id IS NULL OR b.delivery_confirmed<>1 OR b.end_idle='' OR b.end_idle=b.previous_idle)))`},
		{"事件缺少归属运行", `SELECT EXISTS(SELECT 1 FROM agent_flow_events e LEFT JOIN agent_flow_runs r ON r.id=e.run_id WHERE r.id IS NULL)`},
		{"事件数量不一致", `SELECT EXISTS(SELECT 1 FROM agent_flow_runs r WHERE event_count<>(SELECT count(*) FROM agent_flow_events e WHERE e.run_id=r.id))`},
		{"历史反馈内容无法解析", `SELECT EXISTS(SELECT 1 FROM agent_flow_events WHERE (decision<>'' AND NOT json_valid(decision)) OR (usage<>'' AND NOT json_valid(usage)))`},
		{"删除记录与已有记录冲突", `SELECT EXISTS(SELECT 1 FROM flow_deleted_requests d WHERE kind NOT IN ('flow','run') OR id=''
			OR (kind='flow' AND EXISTS(SELECT 1 FROM agent_flows WHERE id=d.id))
			OR (kind='run' AND EXISTS(SELECT 1 FROM agent_flow_runs WHERE id=d.id)))`},
	} {
		var blocked bool
		if err := tx.QueryRowContext(ctx, check.query).Scan(&blocked); err != nil {
			return fmt.Errorf("读取旧版编排记录失败，%w", err)
		}
		if blocked {
			return fmt.Errorf("无法转换编排副本，%s", check.reason)
		}
	}
	return nil
}
