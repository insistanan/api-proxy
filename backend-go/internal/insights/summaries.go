package insights

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type SummaryQuote struct {
	Quote string `json:"quote"`
	Turn  int    `json:"turn"`
	Why   string `json:"why"`
}
type SummaryContent struct {
	Goal     string         `json:"goal"`
	Progress string         `json:"progress"`
	Stuck    string         `json:"stuck"`
	Roasts   []SummaryQuote `json:"roasts"`
	Praises  []SummaryQuote `json:"praises"`
	Mood     string         `json:"mood"`
	Outcome  string         `json:"outcome"`
}
type Summary struct {
	SessionKey   string         `json:"sessionKey"`
	Content      SummaryContent `json:"content"`
	TurnsCovered int            `json:"turnsCovered"`
	UpdatedAt    int64          `json:"updatedAt"`
}

func summaryJobID(key string, turns int, ended bool) string {
	return fmt.Sprintf("summary-%x-%d-%t", sha256.Sum256([]byte(key)), turns, ended)
}

func (s *Service) scheduleSummaries(ctx context.Context, backfill bool) error {
	query := `SELECT s.session_key,s.user_turns,s.ended_at,s.local_revision FROM sessions s LEFT JOIN summaries u USING(session_key)
		WHERE s.subagent=0 AND s.member_key<>'' AND s.user_turns>=3 AND s.ended_at>0 AND s.last_at<=? AND COALESCE(u.status,'')<>'completed'`
	args := []any{time.Now().Add(-3 * time.Hour).UnixMilli()}
	if backfill {
		query += ` AND s.ended_at>0 AND s.last_at>=?`
		args = append(args, time.Now().AddDate(0, 0, -7).UnixMilli())
	} else {
		var since int64
		if err := s.store.db.QueryRowContext(ctx, `SELECT CAST(COALESCE((SELECT value FROM meta WHERE key='chat_materials_since'),'0') AS INTEGER)`).Scan(&since); err != nil {
			return err
		}
		query += ` AND (s.last_at>=? OR s.ended_at>=?)`
		args = append(args, since, since)
	}
	query += ` ORDER BY (SELECT count(*) FROM summaries WHERE member_key=s.member_key AND status='completed'),s.last_at DESC`
	rows, err := s.store.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	type pending struct {
		key      string
		turns    int
		ended    int64
		revision string
	}
	all := []pending{}
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.key, &p.turns, &p.ended, &p.revision); err != nil {
			rows.Close()
			return err
		}
		all = append(all, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	enqueued := 0
	for _, p := range all {
		id := summaryJobID(p.key, p.turns, p.ended > 0)
		if p.revision != "" {
			id += fmt.Sprintf("-%x", sha256.Sum256([]byte(p.revision)))
		}
		inserted, err := s.store.enqueueJob(ctx, id, "summary", p.key)
		if err != nil {
			return err
		}
		if inserted {
			enqueued++
			if enqueued >= 20 {
				break
			}
		}
	}
	return nil
}

type summaryTurn struct {
	Number        int    `json:"number"`
	UserText      string `json:"userText"`
	AssistantText string `json:"assistantText,omitempty"`
}

// summaryTurns 只保留主人与助手的对话文字，不喂工具调用、参数和底层日志，
// 让日记更像人对一件事的回忆，而不是把接口名和报错码搬进群聊。
func summaryTurns(turns []Turn) []summaryTurn {
	result := make([]summaryTurn, len(turns))
	for i, turn := range turns {
		userText, _ := limitContext(turn.UserText, 6000)
		assistantText, _ := limitContext(turn.AssistantText, 6000)
		result[i] = summaryTurn{Number: turn.Number, UserText: userText, AssistantText: assistantText}
	}
	return result
}

func batchSummaryTurns(turns []Turn) ([][]Turn, error) {
	batches := [][]Turn{}
	start, tokens := 0, 0
	for i, turn := range turns {
		encoded, err := json.Marshal(summaryTurns([]Turn{turn})[0])
		if err != nil {
			return nil, err
		}
		cost := tokenusage.EstimateTokens(string(encoded)) + 1
		if tokens > 0 && tokens+cost > 23000 {
			batches = append(batches, turns[start:i])
			start, tokens = i, 0
		}
		tokens += cost
	}
	if start < len(turns) {
		batches = append(batches, turns[start:])
	}
	return batches, nil
}

func (s *Service) generateSummary(ctx context.Context, job Job) error {
	detail, err := s.store.Session(ctx, job.Target, false)
	if err != nil {
		return err
	}
	if detail.Session.EndedAt == 0 || detail.Session.LastAt > time.Now().Add(-3*time.Hour).UnixMilli() {
		return fmt.Errorf("会话尚未静置满 3 小时")
	}
	turns := s.redactTurns(detail.Turns)
	var previous SummaryContent
	var completed bool
	err = s.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM summaries WHERE session_key=? AND status='completed')`, job.Target).Scan(&completed)
	if err != nil {
		return err
	}
	if completed {
		return nil
	}
	system, err := promptText("summary")
	if err != nil {
		return err
	}
	batches, err := batchSummaryTurns(turns)
	if err != nil {
		return err
	}
	dropped := 0
	for _, batch := range batches {
		input, err := json.Marshal(map[string]any{"previous": previous, "ended": detail.Session.EndedAt > 0, "turns": summaryTurns(batch)})
		if err != nil {
			return err
		}
		result, err := s.text(ctx, TextRequest{Model: detail.Session.TopModel, System: system, Input: s.redact(string(input)), APIType: "insights_summary", SessionKey: job.Target, ReasoningEffort: "high", TimeoutSecs: 300, MaxTokens: 4096})
		if err != nil {
			return err
		}
		var content SummaryContent
		if err := ParseOutput(s.redact(result.Text), &content); err != nil {
			return err
		}
		if content.Roasts == nil {
			content.Roasts = []SummaryQuote{}
		}
		if content.Praises == nil {
			content.Praises = []SummaryQuote{}
		}
		if strings.TrimSpace(content.Goal) == "" || strings.TrimSpace(content.Progress) == "" || strings.TrimSpace(content.Mood) == "" || len(content.Roasts) > 3 || len(content.Praises) > 3 {
			return fmt.Errorf("摘要缺少必填字段或引用超过 3 条")
		}
		switch content.Outcome {
		case "done", "partial", "abandoned", "ongoing":
		default:
			return fmt.Errorf("无效的会话结果 %q", content.Outcome)
		}
		var count int
		content.Roasts, count = validateQuotes(content.Roasts, turns)
		dropped += count
		content.Praises, count = validateQuotes(content.Praises, turns)
		dropped += count
		previous = content
	}
	data, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	_, err = s.store.db.ExecContext(ctx, `INSERT INTO summaries(session_key,member_key,summary_json,turns_covered,model,status,updated_at,source_ended_at,source_revision) VALUES(?,?,?,?,?,'completed',?,?,?)
		ON CONFLICT(session_key) DO UPDATE SET member_key=excluded.member_key,summary_json=excluded.summary_json,turns_covered=excluded.turns_covered,model=excluded.model,status='completed',error='',updated_at=excluded.updated_at,source_ended_at=excluded.source_ended_at,source_revision=excluded.source_revision WHERE summaries.status<>'completed'`, job.Target, detail.Session.MemberKey, string(data), len(turns), detail.Session.TopModel, time.Now().UnixMilli(), detail.Session.EndedAt, detail.Session.LocalRevision)
	if err != nil {
		return err
	}
	if dropped > 0 {
		log.Printf("[Insights-Summary] 会话 %s 已丢弃 %d 条未通过原文校验的引用", job.Target, dropped)
	}
	return nil
}

func validateQuotes(quotes []SummaryQuote, turns []Turn) ([]SummaryQuote, int) {
	texts := map[int]string{}
	for _, t := range turns {
		texts[t.Number] = t.UserText
	}
	valid := []SummaryQuote{}
	dropped := 0
	for _, q := range quotes {
		text, ok := texts[q.Turn]
		if !ok || q.Quote == "" || !strings.Contains(text, q.Quote) || strings.TrimSpace(q.Why) == "" || utf8.RuneCountInString(q.Why) > 60 {
			dropped++
			continue
		}
		valid = append(valid, q)
	}
	return valid, dropped
}

func (s *Store) memberSummaries(ctx context.Context, key string, limit int) ([]Summary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_key,summary_json,turns_covered,updated_at FROM summaries WHERE member_key=? AND status='completed' ORDER BY updated_at DESC,session_key LIMIT ?`, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Summary{}
	for rows.Next() {
		var summary Summary
		var raw string
		if err := rows.Scan(&summary.SessionKey, &raw, &summary.TurnsCovered, &summary.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &summary.Content); err != nil {
			return nil, err
		}
		all = append(all, summary)
	}
	return all, rows.Err()
}

func (s *Service) schedulePersonas(ctx context.Context) error {
	rows, err := s.store.db.QueryContext(ctx, `SELECT m.member_key,count(u.session_key) FROM members m JOIN summaries u ON u.member_key=m.member_key AND u.status='completed'
		WHERE m.persona_locked=0 GROUP BY m.member_key HAVING count(u.session_key)>=3 AND (m.persona='' OR count(u.session_key)-m.persona_summary_count>=5)`)
	if err != nil {
		return err
	}
	type target struct {
		key   string
		count int
	}
	all := []target{}
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.key, &t.count); err != nil {
			rows.Close()
			return err
		}
		all = append(all, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, t := range all {
		if _, err := s.store.enqueueJob(ctx, fmt.Sprintf("persona-%s-%d", t.key, t.count), "persona", t.key); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) generatePersona(ctx context.Context, job Job) error {
	member, err := s.store.member(ctx, job.Target)
	if err != nil {
		return err
	}
	if member.PersonaLocked {
		return nil
	}
	summaries, err := s.store.memberSummaries(ctx, job.Target, 20)
	if err != nil {
		return err
	}
	members, err := s.store.Members(ctx)
	if err != nil {
		return err
	}
	type peerPersona struct {
		Nickname string `json:"nickname"`
		Persona  string `json:"persona"`
	}
	others := []peerPersona{}
	for _, peer := range members {
		if peer.Key != member.Key && strings.TrimSpace(peer.Persona) != "" {
			others = append(others, peerPersona{Nickname: memberName(peer), Persona: firstRunes(peer.Persona, 160)})
		}
	}
	payload := map[string]any{"nickname": memberName(member), "previous": member.Persona, "summaries": chatDiaries(summaries)}
	if len(others) > 0 {
		payload["others"] = others
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	system, err := promptText("persona")
	if err != nil {
		return err
	}
	result, err := s.text(ctx, TextRequest{Model: member.TopModel, System: system, Input: s.redact(string(input)), APIType: "insights_persona", ReasoningEffort: "high", TimeoutSecs: 300, MaxTokens: 4096})
	if err != nil {
		return err
	}
	persona := strings.TrimSpace(s.redact(result.Text))
	if persona == "" || utf8.RuneCountInString(persona) > 600 {
		return fmt.Errorf("人设为空或超过 600 字")
	}
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	now := time.Now().UnixMilli()
	resultSQL, err := tx.ExecContext(ctx, `UPDATE members SET persona=?,persona_summary_count=?,persona_updated_at=?,joined_at=CASE WHEN joined_at=0 THEN ? ELSE joined_at END
		WHERE member_key=? AND persona_locked=0 AND persona_updated_at=?`, persona, member.SummaryCount, now, now, member.Key, member.PersonaUpdatedAt)
	if err != nil {
		return err
	}
	count, err := resultSQL.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrConflict
	}
	if member.JoinedAt == 0 {
		name := member.Nickname
		if name == "" {
			name = member.DisplayName
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chat_messages(kind,content,visible_at,created_at) VALUES('system',?,?,?)`, name+"加入了群聊", now, now); err != nil {
			return err
		}
		queue, err := readMeta(ctx, tx, "chat_welcome_member")
		if err != nil {
			return err
		}
		for key, value := range map[string]string{"chat_active_until": fmt.Sprint(now + (2 * time.Hour).Milliseconds()), "chat_active_rounds": "0", "chat_welcome_member": enqueueWelcome(queue, member.Key), "chat_next_round_at": "0"} {
			if err := writeMeta(ctx, tx, key, value); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if member.JoinedAt == 0 {
		s.wake(wakeChatSpeech)
	}
	return nil
}

func (s *Service) runChatJob(ctx context.Context, kind string, run func(context.Context, Job) error) error {
	job, err := s.store.claimJob(ctx, kind)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	err = run(ctx, job)
	if err != nil && ctx.Err() == nil && !errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
		log.Printf("[Insights-Job] %s 任务失败: %s", kind, s.redact(err.Error()))
	}
	if err := s.store.finishJob(ctx, job, err, s.redact); err != nil {
		return err
	}
	return nil
}
