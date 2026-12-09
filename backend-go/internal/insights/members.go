package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Member struct {
	Key                 string        `json:"key"`
	Family              string        `json:"family"`
	DisplayName         string        `json:"displayName"`
	Nickname            string        `json:"nickname"`
	TopModel            string        `json:"topModel"`
	Routing             MemberRouting `json:"routing"`
	Persona             string        `json:"persona"`
	PersonaLocked       bool          `json:"personaLocked"`
	PersonaSummaryCount int           `json:"personaSummaryCount"`
	PersonaUpdatedAt    int64         `json:"personaUpdatedAt"`
	AvatarMediaID       string        `json:"avatarMediaId"`
	JoinedAt            int64         `json:"joinedAt"`
	LastSpokeAt         int64         `json:"lastSpokeAt"`
	OfflineReason       string        `json:"offlineReason"`
	SummaryCount        int           `json:"summaryCount"`
	LatestSummaryAt     int64         `json:"latestSummaryAt"`
}

const memberColumns = `m.member_key,m.family,m.display_name,m.nickname,m.top_model,m.persona,m.persona_locked,m.persona_summary_count,m.persona_updated_at,m.avatar_media_id,m.joined_at,m.last_spoke_at,m.offline_reason,(SELECT count(*) FROM summaries s WHERE s.member_key=m.member_key AND s.status='completed'),COALESCE((SELECT max(updated_at) FROM summaries s WHERE s.member_key=m.member_key AND s.status='completed'),0),m.routing_protocol,m.routing_pool_id,m.routing_channel_id,m.routing_model`

func scanMember(row interface{ Scan(...any) error }) (Member, error) {
	var m Member
	err := row.Scan(&m.Key, &m.Family, &m.DisplayName, &m.Nickname, &m.TopModel, &m.Persona, &m.PersonaLocked, &m.PersonaSummaryCount, &m.PersonaUpdatedAt, &m.AvatarMediaID, &m.JoinedAt, &m.LastSpokeAt, &m.OfflineReason, &m.SummaryCount, &m.LatestSummaryAt, &m.Routing.Protocol, &m.Routing.PoolID, &m.Routing.ChannelID, &m.Routing.Model)
	return m, err
}
func (s *Store) member(ctx context.Context, key string) (Member, error) {
	m, err := scanMember(s.db.QueryRowContext(ctx, `SELECT `+memberColumns+` FROM members m WHERE m.member_key=?`, key))
	if err == sql.ErrNoRows {
		return m, ErrNotFound
	}
	return m, err
}
func (s *Store) Members(ctx context.Context) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+memberColumns+` FROM members m WHERE m.persona<>'' ORDER BY m.joined_at,m.member_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []Member{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

type MemberEdit struct {
	Nickname string         `json:"nickname"`
	Persona  string         `json:"persona"`
	Locked   bool           `json:"locked"`
	Routing  *MemberRouting `json:"routing"`
}

func (s *Service) UpdateMember(ctx context.Context, key string, edit MemberEdit) error {
	nickname := s.redact(strings.TrimSpace(edit.Nickname))
	persona := s.redact(edit.Persona)
	if utf8.RuneCountInString(nickname) > 40 || strings.TrimSpace(persona) == "" || utf8.RuneCountInString(persona) > 2000 {
		return fmt.Errorf("%w: 昵称最多 40 字，人设必须为 1–2000 字", ErrInvalidInput)
	}
	// 旧客户端不传 routing 时保留覆盖；显式空对象才恢复自动路由。
	routingSQL := ""
	args := []any{nickname, persona, edit.Locked, persona, time.Now().UnixMilli()}
	if edit.Routing != nil {
		routing := *edit.Routing
		if err := routing.normalize(); err != nil {
			return err
		}
		routingSQL = ",routing_protocol=?,routing_pool_id=?,routing_channel_id=?,routing_model=?"
		args = append(args, routing.Protocol, routing.PoolID, routing.ChannelID, routing.Model)
	}
	args = append(args, key)
	// 只在人设内容实际变化时推进时间，避免路由修改与人设任务冲突。
	result, err := s.store.db.ExecContext(ctx, `UPDATE members SET nickname=?,persona=?,persona_locked=?,
		persona_updated_at=CASE WHEN persona<>? THEN ? ELSE persona_updated_at END`+routingSQL+` WHERE member_key=? AND persona<>''`, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}
func (s *Service) QueueAvatar(ctx context.Context, key string) error {
	if !s.settings().GroupChat.Enabled {
		return fmt.Errorf("%w: 请先启用群聊", ErrInvalidInput)
	}
	member, err := s.store.member(ctx, key)
	if err != nil {
		return err
	}
	if member.Persona == "" {
		return fmt.Errorf("%w: 成员尚未生成设定", ErrInvalidInput)
	}
	id, err := newID("avatar-")
	if err != nil {
		return err
	}
	result, err := s.store.db.ExecContext(ctx, `INSERT INTO jobs(job_id,kind,target,status) SELECT ?,'avatar',?,'pending'
		WHERE EXISTS(SELECT 1 FROM members WHERE member_key=? AND persona<>'') AND NOT EXISTS(SELECT 1 FROM jobs WHERE kind='avatar' AND target=? AND status IN ('pending','running'))`, id, key, key, key)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrConflict
	}
	s.wake(wakeChatJobs)
	return nil
}

func (s *Service) syncMembers(ctx context.Context) error {
	rows, err := s.store.db.QueryContext(ctx, `WITH observed AS (
		SELECT s.member_key,m.resolved_model,m.success AS weight FROM session_models m JOIN sessions s USING(session_key)
		WHERE s.subagent=0 AND s.member_key<>'' AND s.last_at>=? AND m.success>0
		UNION ALL
		SELECT s.member_key,s.top_model,1 FROM sessions s WHERE s.subagent=0 AND s.local_key<>'' AND s.member_key<>'' AND s.last_at>=?
		AND NOT EXISTS(SELECT 1 FROM session_models m WHERE m.session_key=s.session_key AND m.success>0)
	) SELECT member_key,resolved_model,sum(weight) FROM observed GROUP BY member_key,resolved_model ORDER BY member_key,sum(weight) DESC,resolved_model`, time.Now().AddDate(0, 0, -30).UnixMilli(), time.Now().AddDate(0, 0, -30).UnixMilli())
	if err != nil {
		return err
	}
	type representative struct {
		key, model string
		family     ModelFamily
		count      int
	}
	all := []representative{}
	seen := map[string]bool{}
	for rows.Next() {
		var r representative
		if err := rows.Scan(&r.key, &r.model, &r.count); err != nil {
			rows.Close()
			return err
		}
		family, err := IdentifyModelFamily(r.model)
		if err != nil {
			rows.Close()
			return err
		}
		if family.Key != r.key {
			continue
		}
		if !seen[r.key] {
			seen[r.key] = true
			r.family = family
			all = append(all, r)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, r := range all {
		family := r.family
		_, err := s.store.db.ExecContext(ctx, `INSERT INTO members(member_key,family,display_name,nickname,top_model) VALUES(?,?,?,?,?) ON CONFLICT(member_key) DO UPDATE SET top_model=excluded.top_model`, r.key, family.Key, family.DisplayName, family.Nickname, r.model)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) generateAvatar(ctx context.Context, job Job) error {
	member, err := s.store.member(ctx, job.Target)
	if err != nil {
		return err
	}
	system, err := promptText("avatar")
	if err != nil {
		return err
	}
	input, err := json.Marshal(map[string]string{"nickname": memberName(member), "family": member.Family, "display_name": member.DisplayName, "persona": member.Persona})
	if err != nil {
		return err
	}
	output, err := s.text(ctx, member.textRequest(TextRequest{System: system, Input: s.redact(string(input)), APIType: "insights_avatar", ReasoningEffort: "high", TimeoutSecs: 120, MaxTokens: 2048}))
	if err != nil {
		return err
	}
	prompt := strings.TrimSpace(s.redact(output.Text))
	if prompt == "" || utf8.RuneCountInString(prompt) > 300 {
		return fmt.Errorf("头像描述为空或超过 300 字")
	}
	image, err := s.image(ctx, prompt)
	if err != nil {
		return err
	}
	if err := validateMedia(image); err != nil {
		return err
	}
	writeCtx := context.WithoutCancel(ctx)
	tx, err := s.store.db.BeginTx(writeCtx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	var oldMedia string
	if err := tx.QueryRowContext(writeCtx, `SELECT avatar_media_id FROM members WHERE member_key=?`, member.Key).Scan(&oldMedia); err != nil {
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		return err
	}
	id, err := newID("media-")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(writeCtx, `INSERT INTO media(media_id,mime,bytes,data,created_at) VALUES(?,?,?,?,?)`, id, image.MIME, len(image.Data), image.Data, time.Now().UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(writeCtx, `UPDATE members SET avatar_media_id=? WHERE member_key=?`, id, member.Key); err != nil {
		return err
	}
	if oldMedia != "" {
		if _, err := tx.ExecContext(writeCtx, `DELETE FROM media WHERE media_id=?`, oldMedia); err != nil {
			return err
		}
	}
	return tx.Commit()
}
