package insights

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// LocalSource 由装配层连接共享本地历史阅读器。insights 不解析任何客户端文件格式。
type LocalSource interface {
	ReadLocal(context.Context, map[string]string, func(LocalSession) error) error
}

const LocalAnalysisComplete = "analysis-complete"

type LocalSession struct {
	Deferred                         bool
	Key, Revision, ID, Client, Title string
	Updated                          int64
	Transcript                       Transcript
	Models                           []string
	Notices                          []string
}

func (s *Store) localRevisions(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.local_key,CASE WHEN EXISTS(SELECT 1 FROM summaries u WHERE u.session_key=r.session_key AND u.status='completed') THEN 'analysis-complete' ELSE r.revision END FROM local_revisions r`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var key, revision string
		if err := rows.Scan(&key, &revision); err != nil {
			return nil, err
		}
		result[key] = revision
	}
	return result, rows.Err()
}

func (s *Store) applyLocalSession(ctx context.Context, local LocalSession, now time.Time) error {
	if local.Deferred {
		_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_at=MAX(last_at,?),ended_at=0 WHERE local_key=?`, local.Updated, local.Key)
		return err
	}
	if local.Key == "" || local.Revision == "" || local.ID == "" || local.Updated <= 0 {
		return fmt.Errorf("本地历史缺少身份、修订或更新时间")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	key := ""
	err = tx.QueryRowContext(ctx, `SELECT session_key FROM local_revisions WHERE local_key=?`, local.Key).Scan(&key)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	client := local.Client
	if client == "claude" {
		client = "claude-code"
	}
	if key == "" {
		// 只有明确且唯一的原生会话 ID 才关联，绝不按标题或文字相似度猜测。
		rows, err := tx.QueryContext(ctx, `SELECT session_key FROM sessions WHERE conversation_id=? AND subagent=0 AND local_key='' AND (client_family=? OR client_family IN ('','unknown'))`, local.ID, client)
		if err != nil {
			return err
		}
		keys := []string{}
		for rows.Next() {
			var candidate string
			if err := rows.Scan(&candidate); err != nil {
				rows.Close()
				return err
			}
			keys = append(keys, candidate)
		}
		rowErr := rows.Err()
		if err := rows.Close(); err != nil {
			return err
		}
		if rowErr != nil {
			return rowErr
		}
		if len(keys) == 1 {
			key = keys[0]
		} else {
			key = "local:" + local.Key
		}
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review_tasks WHERE session_key=? AND status='running') OR EXISTS(SELECT 1 FROM jobs WHERE target=? AND status='running')`, key, key).Scan(&busy); err != nil {
		return err
	}
	if busy {
		// 保留旧修订，下次扫描重试，确保正在执行的任务读取稳定轮次。
		return nil
	}
	first := local.Updated
	for _, turn := range local.Transcript.Turns {
		if turn.At > 0 && turn.At < first {
			first = turn.At
		}
	}
	ended := int64(0)
	if local.Updated <= now.Add(-3*time.Hour).UnixMilli() {
		ended = now.UnixMilli()
	}
	models, err := json.Marshal(local.Models)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO sessions(session_key,conversation_id,client_family,local_key,title,first_at,last_at,user_turns,incomplete,incomplete_reason,ended_at,models_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(session_key) DO UPDATE SET
		local_key=excluded.local_key,title=excluded.title,first_at=MIN(first_at,excluded.first_at),last_at=MAX(last_at,excluded.last_at),
		user_turns=excluded.user_turns,incomplete=excluded.incomplete,incomplete_reason=excluded.incomplete_reason,
		ended_at=CASE WHEN excluded.ended_at>0 AND ended_at>0 THEN ended_at ELSE excluded.ended_at END,
		models_json=(SELECT json_group_array(value) FROM (SELECT value FROM json_each(excluded.models_json)
		UNION SELECT resolved_model FROM session_models WHERE session_key=sessions.session_key AND success>0))`, key, local.ID, client, local.Key, local.Title, first, local.Updated, len(local.Transcript.Turns), len(local.Notices) > 0, strings.Join(local.Notices, "；"), ended, string(models))
	if err != nil {
		return err
	}
	// 本地快照是完整活动分支，必须替换旧轮次，不能按重复的「继续」拼接。
	if _, err := tx.ExecContext(ctx, `DELETE FROM turns WHERE session_key=?`, key); err != nil {
		return err
	}
	for i, turn := range local.Transcript.Turns {
		turn.Number = i + 1
		if err := saveTurn(ctx, tx, key, turn); err != nil {
			return err
		}
	}
	// OpenCode 的数据库修订会受其他会话影响；日记只随本会话的可见内容变化。
	content, err := json.Marshal(struct {
		Transcript Transcript
		Models     []string
	}{local.Transcript, local.Models})
	if err != nil {
		return err
	}
	contentRevision := fmt.Sprintf("%x", sha256.Sum256(content))
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET local_revision=? WHERE session_key=?`, contentRevision, key); err != nil {
		return err
	}
	{
		// 网关观测的实际模型优先；本地记录不伪造渠道与成功次数。
		top := ""
		var family ModelFamily
		if len(local.Models) > 0 {
			top = local.Models[0]
			family, err = IdentifyModelFamily(top)
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET top_model=CASE WHEN EXISTS(SELECT 1 FROM session_models WHERE session_key=? AND success>0) THEN top_model ELSE ? END,
			member_key=CASE WHEN EXISTS(SELECT 1 FROM session_models WHERE session_key=? AND success>0) THEN member_key ELSE ? END WHERE session_key=?`, key, top, key, family.Key, key); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO local_revisions(local_key,revision,session_key) VALUES(?,?,?) ON CONFLICT(local_key) DO UPDATE SET revision=excluded.revision,session_key=excluded.session_key`, local.Key, local.Revision, key); err != nil {
		return err
	}
	return tx.Commit()
}
