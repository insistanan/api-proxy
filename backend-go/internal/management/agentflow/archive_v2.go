package agentflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// ArchiveCounts 只返回数量，避免将历史任务、会话和工作区写入迁移日志。
type ArchiveCounts struct {
	Flows, Runs, Events, Deleted, Images int64
}

// ArchiveV2Snapshot 只处理停机后取得的独立快照。原库保留旧轮次、控制尝试及边界证据。
// 生成的候选库没有任何活动计划，发布到正式目录是单独的运维步骤。
func ArchiveV2Snapshot(ctx context.Context, dir string) (result ArchiveCounts, err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return result, err
	}
	if err := checkArchiveDir(dir); err != nil {
		return result, err
	}
	source := filepath.Join(dir, "runtime-v2.db")
	before, err := snapshotHash(source)
	if err != nil {
		return result, err
	}
	name := filepath.ToSlash(source)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	uri := url.URL{Scheme: "file", Path: name, RawQuery: "mode=ro&immutable=1"}
	old, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return result, err
	}
	old.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, old.Close()) }()
	read, err := old.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer sqlitedb.Rollback(read, "AgentFlow-Archive")
	if err := validateV2Snapshot(ctx, read); err != nil {
		return result, err
	}
	file, err := os.CreateTemp(dir, ".archive-*.db")
	if err != nil {
		return result, err
	}
	temp := file.Name()
	defer func() { err = errors.Join(err, os.Remove(temp)) }()
	if err := file.Close(); err != nil {
		return result, err
	}
	candidate, err := Open(ctx, temp)
	if err != nil {
		return result, err
	}
	result, err = sqlitedb.TxResult(ctx, candidate.db, nil, "AgentFlow-Archive", func(write *sql.Tx) (ArchiveCounts, error) {
		return candidate.copyArchive(ctx, read, write)
	})
	if err == nil {
		var busy, pages, copied int
		err = candidate.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &copied)
		if err == nil && (busy != 0 || pages != copied) {
			err = errors.New("归档数据尚未全部写入候选库")
		}
	}
	if err := errors.Join(err, candidate.Close(), read.Commit()); err != nil {
		return ArchiveCounts{}, err
	}
	if err := preflightFile(ctx, temp); err != nil {
		return ArchiveCounts{}, err
	}
	if err := checkArchiveDir(dir); err != nil {
		return ArchiveCounts{}, err
	}
	after, err := snapshotHash(source)
	if err != nil {
		return ArchiveCounts{}, err
	}
	if [sha256.Size]byte(before) != [sha256.Size]byte(after) {
		return ArchiveCounts{}, errors.New("旧库副本在转换期间发生了变化，请重新取得一致备份")
	}
	if err := ctx.Err(); err != nil {
		return ArchiveCounts{}, err
	}
	if err := os.Link(temp, filepath.Join(dir, "runtime-v3.db")); err != nil {
		return ArchiveCounts{}, err
	}
	return result, nil
}

func checkArchiveDir(dir string) error {
	for _, name := range []string{"runtime.db", "runtime-v3.db", "runtime-v2.db-wal", "runtime-v2.db-shm", "runtime-v2.db-journal", "preparation.lock", "gateway.sock"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return fmt.Errorf("备份目录存在 %s，请使用独立的一致快照目录", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "pending"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(entries) != 0 {
		return errors.New("备份中仍有未处理的反馈，请先核对旧版本运行状态")
	}
	return nil
}

func snapshotHash(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("请提供非空的 runtime-v2.db 一致快照")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, err = io.Copy(h, file)
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// v2 和 v3 共用的四张业务表原样复制。表名及列名只取源码常量。
var archiveColumns = map[string]string{
	"agent_flows":           "id,graph,created_at,updated_at",
	"agent_flow_runs":       "id,flow_id,title,source,status,client,model,thinking_level,workspace,prompt,session_id,summary,graph,event_count,created_at,updated_at,completed_at",
	"agent_flow_events":     "id,run_id,node_id,type,channel,text,tool_name,tool_target,session_id,decision,usage,created_at",
	"flow_deleted_requests": "kind,id",
}

func (s *Store) copyArchive(ctx context.Context, read, write *sql.Tx) (ArchiveCounts, error) {
	var counts ArchiveCounts
	images := make(map[string]bool)
	for _, entry := range []struct {
		table string
		count *int64
	}{
		{"agent_flows", &counts.Flows}, {"agent_flow_runs", &counts.Runs},
		{"agent_flow_events", &counts.Events}, {"flow_deleted_requests", &counts.Deleted},
	} {
		if err := copyArchiveTable(ctx, read, write, entry.table, images); err != nil {
			return counts, err
		}
		var want int64
		query := "SELECT count(*) FROM " + entry.table
		if err := read.QueryRowContext(ctx, query).Scan(&want); err != nil {
			return counts, err
		}
		if err := write.QueryRowContext(ctx, query).Scan(entry.count); err != nil {
			return counts, err
		}
		if *entry.count != want {
			return counts, fmt.Errorf("归档表 %s 的记录数不符", entry.table)
		}
	}
	if err := copyArchivedInputs(ctx, read, write); err != nil {
		return counts, err
	}
	// 用详情接口的解码逻辑逐行核对，合法 JSON 也可能不符合决策或用量字段的类型。
	events, err := write.QueryContext(ctx, `SELECT id,run_id,node_id,type,channel,text,tool_name,tool_target,
		session_id,decision,usage,created_at FROM agent_flow_events ORDER BY id`)
	if err != nil {
		return counts, err
	}
	for events.Next() {
		if _, err := scanRunEvent(events); err != nil {
			return counts, errors.Join(err, events.Close())
		}
	}
	if err := errors.Join(events.Err(), events.Close()); err != nil {
		return counts, err
	}
	for id := range images {
		if err := ctx.Err(); err != nil {
			return counts, err
		}
		if _, err := s.Image(id); err != nil {
			return counts, fmt.Errorf("无法核对归档引用的图片 %s，%w", id, err)
		}
		counts.Images++
	}
	return counts, nil
}

// v2 不记录稳定实例范围。保留已确认消息的原客户端和会话归属，只用于阻止重复接入。
func copyArchivedInputs(ctx context.Context, read, write *sql.Tx) error {
	rows, err := read.QueryContext(ctx, `SELECT r.client,t.session_id,t.message_id FROM flow_turns t
		JOIN agent_flow_runs r ON r.id=t.run_id JOIN flow_turn_boundaries b ON b.turn_id=t.id
		WHERE b.delivery_confirmed=1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var client, session, message string
		if err := rows.Scan(&client, &session, &message); err != nil {
			return err
		}
		if !validIdentity(client) || !validIdentity(session) || !validIdentity(message) {
			return errors.New("无法确认旧轮次的客户端、会话或消息编号")
		}
		if _, err := write.ExecContext(ctx, `INSERT INTO flow_archived_inputs(client,session_id,message_id) VALUES(?,?,?)`, client, session, message); err != nil {
			return fmt.Errorf("保存旧消息去重记录失败，%w", err)
		}
	}
	return rows.Err()
}

func copyArchiveTable(ctx context.Context, read, write *sql.Tx, table string, images map[string]bool) error {
	cols := archiveColumns[table]
	names := strings.Split(cols, ",")
	rows, err := read.QueryContext(ctx, "SELECT "+cols+" FROM "+table)
	if err != nil {
		return err
	}
	defer rows.Close()
	marks := strings.Repeat("?,", len(names)-1) + "?"
	insert, err := write.PrepareContext(ctx, "INSERT INTO "+table+"("+cols+") VALUES ("+marks+")")
	if err != nil {
		return err
	}
	defer insert.Close()
	values, ptrs := make([]any, len(names)), make([]any, len(names))
	graph := -1
	for i, col := range names {
		ptrs[i] = &values[i]
		if col == "graph" {
			graph = i
		}
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if graph >= 0 {
			raw, ok := values[graph].(string)
			var flow FlowInput
			if !ok || json.Unmarshal([]byte(raw), &flow) != nil {
				return errors.New("历史画布或运行快照无法解析")
			}
			for _, node := range flow.Nodes {
				for _, id := range node.Images {
					if !imageID.MatchString(id) {
						return errors.New("历史图片引用无效")
					}
					images[id] = true
				}
			}
		}
		if _, err := insert.ExecContext(ctx, values...); err != nil {
			return err
		}
	}
	return rows.Err()
}
