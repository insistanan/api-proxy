package agentflow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// 临时样本只使用已知旧版表结构，不启动旧调度或监督进程。
func makeArchiveFixture(t *testing.T, alter string) (string, string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	s, err := Open(ctx, filepath.Join(dir, "runtime-v2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	imageID, err := s.PutImage(testImage(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.db.ExecContext(ctx, `
		DROP TABLE flow_feedback;
		DROP TABLE flow_commands;
		DROP TABLE flow_control_attempts;
		DROP TABLE flow_turn_boundaries;
		DROP TABLE flow_turns;
		DROP TABLE flow_registrations;
		DROP TABLE flow_archived_inputs;
		DROP TABLE flow_jobs;
		DROP TABLE flow_runtime;
		CREATE TABLE flow_runtime(version INTEGER PRIMARY KEY, imported INTEGER NOT NULL);
		INSERT INTO flow_runtime VALUES(2,1);
		CREATE TABLE flow_jobs(run_id TEXT PRIMARY KEY REFERENCES agent_flow_runs(id) ON DELETE CASCADE,
			state TEXT NOT NULL,wake_at INTEGER NOT NULL DEFAULT 0);
		CREATE INDEX flow_wake ON flow_jobs(wake_at) WHERE wake_at>0;
		CREATE TABLE flow_turns(id TEXT PRIMARY KEY,run_id TEXT NOT NULL REFERENCES flow_jobs(run_id) ON DELETE CASCADE,
			node_id TEXT NOT NULL,session_id TEXT NOT NULL,message_id TEXT NOT NULL,phase TEXT NOT NULL,
			intent TEXT NOT NULL DEFAULT '',report TEXT NOT NULL DEFAULT '',detail TEXT NOT NULL DEFAULT '',
			progress TEXT NOT NULL DEFAULT '',reason TEXT NOT NULL DEFAULT '',dirty INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE flow_turn_boundaries(turn_id TEXT PRIMARY KEY REFERENCES flow_turns(id) ON DELETE CASCADE,
			previous_idle TEXT NOT NULL,end_idle TEXT NOT NULL DEFAULT '',recall_requested INTEGER NOT NULL DEFAULT 0,
			delivery_confirmed INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE flow_control_attempts(turn_id TEXT PRIMARY KEY REFERENCES flow_turns(id) ON DELETE CASCADE,revision INTEGER NOT NULL);
		CREATE INDEX flow_by_run ON flow_turns(run_id);
		CREATE INDEX flow_by_message ON flow_turns(session_id,message_id);
		CREATE INDEX flow_dirty ON flow_turns(dirty) WHERE dirty=1;
		CREATE UNIQUE INDEX flow_live_session ON flow_turns(session_id)
			WHERE session_id<>'' AND phase IN ('reserved','starting','sending','running','unknown');
		CREATE TABLE flow_joins(id TEXT PRIMARY KEY,payload TEXT NOT NULL,expires INTEGER NOT NULL,error TEXT NOT NULL DEFAULT '');
		INSERT INTO flow_deleted_requests VALUES('run','deleted');
		INSERT INTO agent_flows VALUES('template','{"name":"归档画布","nodes":[]}',1,2);
		INSERT INTO agent_flow_runs VALUES('history','template','归档','skill','completed','opencode','example/chat','high',
			'/sample','历史原文','ses_a','交付',?,1,1,2,2);
		INSERT INTO agent_flow_events VALUES(7,'history','first','completed','','交付','','','ses_a','','',2);
		INSERT INTO flow_jobs VALUES('history','{"steps":[{"status":"completed"}]}',0);
		INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase) VALUES('turn','history','first','ses_a','msg_a','succeeded');
		INSERT INTO flow_turn_boundaries VALUES('turn','','msg_idle',0,1);
	`, `{"name":"归档","nodes":[{"id":"first","images":["`+imageID+`"]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if alter != "" {
		if _, err := s.db.ExecContext(ctx, alter); err != nil {
			t.Fatal(err)
		}
	}
	return dir, imageID
}

func TestArchiveV2SnapshotPreservesHistoryWithoutJobs(t *testing.T) {
	ctx := t.Context()
	dir, imageID := makeArchiveFixture(t, "")
	old := filepath.Join(dir, "runtime-v2.db")
	before, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	counts, err := ArchiveV2Snapshot(ctx, dir)
	if err != nil || counts != (ArchiveCounts{Flows: 1, Runs: 1, Events: 1, Deleted: 1, Images: 1}) {
		t.Fatalf("归档数量不符，%+v，%v", counts, err)
	}
	if _, err := ArchiveV2Snapshot(ctx, dir); err == nil {
		t.Fatal("重复归档覆盖了已有结果")
	}
	if after, err := os.ReadFile(old); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("原始快照被改写，%v", err)
	}
	s, err := Open(ctx, filepath.Join(dir, "runtime-v3.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	detail, err := s.GetRun(ctx, "history")
	if err != nil || detail.Run.Execution != nil || detail.Run.Prompt != "历史原文" || detail.Run.Graph == nil ||
		len(detail.Events) != 1 || detail.Events[0].ID != 7 || detail.Events[0].Text != "交付" {
		t.Fatalf("原文、事件或只读状态不符，%v", err)
	}
	if data, err := s.Image(imageID); err != nil || !bytes.Equal(data, testImage(t)) {
		t.Fatalf("图片引用损坏，%v", err)
	}
	s.scheduler = &scheduler{ctx: ctx, wake: make(chan struct{}, 1)}
	s.scheduler.ready.Store(true)
	cmd := Control{CommandID: "archive-request-1234", ControlRevision: 1, Action: "stop"}
	if _, err := s.Control(ctx, "history", cmd); !errors.Is(err, ErrNotFound) {
		t.Fatalf("无执行计划的归档响应了控制命令，%v", err)
	}
	if err := s.DeleteRun(ctx, "history"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("允许删除历史归档，%v", err)
	}
	fixture := newFlowFixture(t)
	s.resolve, s.gate = fixture.resolve, fixture.gate
	oldInput := fixture.native(t, nil)
	oldInput.SessionID, oldInput.MessageID = "ses_a", "msg_a"
	if _, err := s.db.ExecContext(ctx, `UPDATE flow_archived_inputs SET client=? WHERE client='opencode'`, oldInput.Client); err != nil {
		t.Fatal(err)
	}
	if _, err := s.connect(ctx, oldInput, connectRequest{ID: "archived-message-1234", Title: "历史消息"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("已归档的消息被重新接入，%v", err)
	}
	var ok bool
	if err := s.db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM flow_jobs) AND NOT EXISTS(SELECT 1 FROM flow_turns)
		AND EXISTS(SELECT 1 FROM flow_deleted_requests WHERE kind='run' AND id='deleted')`).Scan(&ok); err != nil || !ok {
		t.Fatalf("出现可调度历史或删除去重丢失，%v", err)
	}
}

func TestArchiveV2SnapshotRefusesAmbiguousInput(t *testing.T) {
	for name, change := range map[string]string{
		"接入未处理": `INSERT INTO flow_joins VALUES('join','{}',1,'')`,
		"未投递确认": `UPDATE flow_turn_boundaries SET delivery_confirmed=0`,
		"缺结束标记": `UPDATE flow_turn_boundaries SET end_idle=''`,
		"准备中":   `UPDATE flow_turns SET phase='starting'`,
		"发送中":   `UPDATE flow_turns SET phase='sending'`,
		"结果未知":  `UPDATE flow_turns SET phase='unknown'`,
		"未结算":   `UPDATE agent_flow_runs SET completed_at=0`,
		"反馈未消费": `UPDATE flow_turns SET dirty=1`,
		"事件不符":  `UPDATE agent_flow_runs SET event_count=2`,
		"残留调度":  `UPDATE flow_jobs SET wake_at=1`,
		"未知结构":  `ALTER TABLE flow_turns ADD COLUMN extra TEXT`,
		"图片缺失":  "",
	} {
		t.Run(name, func(t *testing.T) {
			dir, id := makeArchiveFixture(t, change)
			if change == "" {
				if err := os.Remove(filepath.Join(dir, "attachments", id)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ArchiveV2Snapshot(t.Context(), dir); err == nil {
				t.Fatal("有歧义的快照仍能转换")
			}
			if _, err := os.Stat(filepath.Join(dir, "runtime-v3.db")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("失败的转换发布了候选库")
			}
		})
	}
}
