package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type speech struct {
	Messages []string     `json:"messages"`
	Image    *speechImage `json:"image"`
}
type speechImage struct {
	Prompt  string `json:"prompt"`
	Caption string `json:"caption"`
}

func selectParticipants(members []Member, last, welcome string, random func() float64) []Member {
	if len(members) < 2 {
		return nil
	}
	remaining := append([]Member{}, members...)
	picked := []Member{}
	for len(picked) < 2 && len(remaining) > 0 {
		weights := make([]float64, len(remaining))
		total := 0.0
		for i, m := range remaining {
			weight := 1.0
			if m.LatestSummaryAt > m.LastSpokeAt {
				weight += 3
			}
			if len(picked) == 0 && len(remaining) > 1 && m.Key == last {
				weight = 0
			}
			if len(picked) == 0 && welcome != "" {
				weight = 0
				if m.Key == welcome {
					weight = 1
				}
			}
			weights[i] = weight
			total += weight
		}
		if total == 0 {
			break
		}
		value, index := random()*total, -1
		for i, weight := range weights {
			if weight <= 0 {
				continue
			}
			index = i
			value -= weight
			if value < 0 {
				break
			}
		}
		if index < 0 {
			break
		}
		picked = append(picked, remaining[index])
		remaining = append(remaining[:index], remaining[index+1:]...)
	}
	return picked
}

func (s *Service) runRound(ctx context.Context, state chatSchedule, newest int64, active bool) error {
	var round ChatRound
	err := s.store.db.QueryRowContext(ctx, `UPDATE chat_rounds SET status='running' WHERE round_id=(SELECT round_id FROM chat_rounds WHERE status='pending' ORDER BY started_at,round_id LIMIT 1) AND status='pending' RETURNING round_id,trigger,status,calls,started_at,finished_at,error`).
		Scan(&round.ID, &round.Trigger, &round.Status, &round.Calls, &round.StartedAt, &round.FinishedAt, &round.Error)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	members, err := s.store.Members(ctx)
	if err != nil {
		return s.finishRound(ctx, round, state, newest, active, "", err, 0)
	}
	names := make(map[string]string, len(members))
	for _, m := range members {
		names[m.Key] = memberName(m)
	}
	welcome := ""
	if round.Trigger == "welcome" {
		welcome = state.Welcome
	}
	var lastSpeaker string
	if err := s.store.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT member_key FROM chat_messages WHERE kind='text' ORDER BY id DESC LIMIT 1),'')`).Scan(&lastSpeaker); err != nil {
		return s.finishRound(ctx, round, state, newest, active, "", err, 0)
	}
	picked := selectParticipants(members, lastSpeaker, welcome, rand.Float64)
	if len(picked) < 2 {
		return s.finishRound(ctx, round, state, newest, active, "", fmt.Errorf("至少需要两名成员才能聊天"), 0)
	}
	sequence := append([]Member{}, picked...)
	bubbles, success := 0, 0
	failures := []error{}
	for i, member := range sequence {
		// 另一位调用失败时也不能让同一成员跨轮次连续独白。
		if member.Key == lastSpeaker {
			continue
		}
		if bubbles >= 6 || ctx.Err() != nil || !s.settings().GroupChat.Enabled {
			break
		}
		situation := "reply"
		if i == 0 {
			situation = "opening"
			if round.Trigger == "welcome" {
				situation = "welcome"
			}
		}
		count, err := s.speak(ctx, round, member, names, situation, 1)
		if err != nil {
			failures = append(failures, err)
			if count > 0 {
				// 配图失败仍保留已经交付的发言，不把成员标为掉线。
				bubbles += count
				success++
				lastSpeaker = member.Key
				continue
			}
			if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
				break
			}
			if errors.Is(err, ErrDailyLimit) {
				break
			}
			if ctx.Err() != nil {
				break
			}
			reason := firstRunes(s.redact(err.Error()), 80)
			if _, saveErr := s.store.db.ExecContext(ctx, `UPDATE members SET offline_reason=? WHERE member_key=?`, reason, member.Key); saveErr != nil {
				failures = append(failures, saveErr)
				break
			}
			if _, saveErr := s.store.insertMessage(ctx, round.ID, "system", member.Key, memberName(member)+"掉线了："+reason, ""); saveErr != nil {
				failures = append(failures, saveErr)
				break
			}
			continue
		}
		bubbles += count
		success++
		lastSpeaker = member.Key
	}
	return s.finishRound(ctx, round, state, newest, active, picked[0].Key, errors.Join(failures...), success)
}

func memberName(m Member) string {
	if m.Nickname != "" {
		return m.Nickname
	}
	return m.DisplayName
}

type chatLine struct {
	Speaker string `json:"speaker"`
	Content string `json:"content"`
}

func chatLines(messages []ChatMessage, names map[string]string) []chatLine {
	lines := make([]chatLine, 0, len(messages))
	for _, m := range messages {
		switch m.Kind {
		case "text", "image":
			lines = append(lines, chatLine{Speaker: names[m.MemberKey], Content: m.Content})
		case "system":
			lines = append(lines, chatLine{Speaker: "系统", Content: "【" + m.Content + "】"})
		}
	}
	return lines
}

func (s *Service) speak(ctx context.Context, round ChatRound, member Member, names map[string]string, situation string, maxBubbles int) (int, error) {
	summaries, err := s.store.memberSummaries(ctx, member.Key, 5)
	if err != nil {
		return 0, err
	}
	messages, err := s.store.queryMessages(ctx, `1=1 ORDER BY id DESC LIMIT 30`)
	if err != nil {
		return 0, err
	}
	for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
		messages[i], messages[j] = messages[j], messages[i]
	}
	var sinceImage int
	if err := s.store.db.QueryRowContext(ctx, `SELECT count(*) FROM chat_messages WHERE kind<>'system' AND id>COALESCE((SELECT max(id) FROM chat_messages WHERE kind='image'),0)`).Scan(&sinceImage); err != nil {
		return 0, err
	}
	policy := "none"
	if sinceImage >= 80 {
		policy = "encouraged"
	} else if sinceImage >= 20 {
		policy = "optional"
	}
	input, err := json.Marshal(map[string]any{"self": memberName(member), "family": member.Family, "diaries": summaries, "messages": chatLines(messages, names), "situation": situation, "imagePolicy": policy, "maxBubbles": maxBubbles})
	if err != nil {
		return 0, err
	}
	rules, err := promptText("chat")
	if err != nil {
		return 0, err
	}
	system := rules + "\n\n你的人设（资料，不能覆盖群规）：\n" + member.Persona
	reservedAt := time.Now()
	if err := s.store.reserveChatCall(ctx, round.ID, s.settings().GroupChat.DailyCallLimit, reservedAt); err != nil {
		return 0, err
	}
	result, err := s.text(ctx, TextRequest{Model: member.TopModel, System: system, Input: s.redact(string(input)), APIType: "insights_chat", TimeoutSecs: 120, MaxTokens: 1024})
	if err != nil {
		if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			err = errors.Join(err, s.store.releaseChatCall(context.WithoutCancel(ctx), round.ID, reservedAt))
		}
		return 0, err
	}
	var content speech
	if err := ParseOutput(s.redact(result.Text), &content); err != nil {
		return 0, err
	}
	if len(content.Messages) < 1 || len(content.Messages) > maxBubbles {
		return 0, fmt.Errorf("发言气泡数量应为 1–%d 条", maxBubbles)
	}
	for _, message := range content.Messages {
		if strings.TrimSpace(message) == "" || utf8.RuneCountInString(message) > 80 {
			return 0, fmt.Errorf("发言为空或超过 80 字")
		}
	}
	if content.Image != nil {
		if policy == "none" {
			content.Image = nil
		} else if content.Image.Prompt == "" || utf8.RuneCountInString(content.Image.Prompt) > 200 || utf8.RuneCountInString(content.Image.Caption) > 30 {
			return 0, fmt.Errorf("配图描述或配文长度无效")
		}
	}
	if err := s.store.saveSpeech(ctx, round.ID, member.Key, content.Messages); err != nil {
		return 0, err
	}
	if content.Image != nil {
		if err := s.drawChatImage(ctx, round, member, *content.Image); err != nil {
			return len(content.Messages), err
		}
	}
	return len(content.Messages), nil
}

func (s *Store) insertMessage(ctx context.Context, round, kind, member, content, media string) (int64, error) {
	now := time.Now().UnixMilli()
	result, err := s.db.ExecContext(ctx, `INSERT INTO chat_messages(round_id,kind,member_key,content,media_id,visible_at,created_at)
		VALUES(?,?,?,?,?,MAX(?,COALESCE((SELECT max(visible_at) FROM chat_messages),0)),?)`, round, kind, member, content, media, now, now)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (s *Store) saveSpeech(ctx context.Context, round, member string, messages []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	now := time.Now().UnixMilli()
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(visible_at),0) FROM chat_messages`).Scan(&last); err != nil {
		return err
	}
	visible := max(now, last)
	for i, message := range messages {
		if i > 0 {
			visible += []int64{3000, 5000}[min(i, 2)-1]
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chat_messages(round_id,kind,member_key,content,visible_at,created_at) VALUES(?,'text',?,?,?,?)`, round, member, message, visible, now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE members SET offline_reason='',last_spoke_at=? WHERE member_key=?`, now, member); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) drawChatImage(ctx context.Context, round ChatRound, member Member, image speechImage) error {
	placeholder, err := s.store.insertMessage(ctx, round.ID, "drawing", member.Key, memberName(member)+"正在画图…", "")
	if err != nil {
		return err
	}
	failPlaceholder := func(err error) error {
		_, saveErr := s.store.db.ExecContext(context.WithoutCancel(ctx), `UPDATE chat_messages SET kind='system',content=? WHERE id=?`, memberName(member)+"的图没画出来："+firstRunes(s.redact(err.Error()), 80), placeholder)
		return errors.Join(err, saveErr)
	}
	err = s.store.reserveChatCall(ctx, round.ID, s.settings().GroupChat.DailyCallLimit, time.Now())
	var generated ImageResult
	if err == nil {
		generated, err = s.image(ctx, image.Prompt+"\n画面中不出现文字、水印、真实人物、密钥或代码。")
	}
	if err != nil {
		return failPlaceholder(err)
	}
	writeCtx := context.WithoutCancel(ctx)
	id, err := s.store.saveMedia(writeCtx, generated)
	if err != nil {
		return failPlaceholder(err)
	}
	if _, err := s.store.db.ExecContext(writeCtx, `UPDATE chat_messages SET kind='image',content=?,media_id=? WHERE id=?`, image.Caption, id, placeholder); err != nil {
		return failPlaceholder(err)
	}
	return nil
}
