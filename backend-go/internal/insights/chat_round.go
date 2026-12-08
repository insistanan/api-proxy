package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// chatCue 描述一次发言在本轮中的位置与方向。mode 为 work 时提供日记，free 时不提供，
// 让大约一半的轮次跳出“工作复盘”，聊群友、性格或轻松话题。
type chatCue struct {
	situation, mode, topic string
	maxBubbles             int
}

const (
	chatMaxBubbles = 2
	// 提示词要求每条不超过 80 字；校验留出余量，避免一两个字的超出就整条作废并标记掉线。
	chatMessageRuneLimit = 120
)

func selectParticipants(members []Member, count int, last, welcome string, random func() float64) []Member {
	if len(members) < 2 {
		return nil
	}
	remaining := append([]Member{}, members...)
	picked := []Member{}
	for len(picked) < count && len(remaining) > 0 {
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

// planRound 决定本轮发言顺序：成员足够时偶尔三人接话，两人时偶尔由开场者再回一句。
func planRound(members []Member, last, welcome string, random func() float64) []Member {
	count := 2
	if len(members) >= 3 && random() < 0.4 {
		count = 3
	}
	picked := selectParticipants(members, count, last, welcome, random)
	if len(picked) == 2 && random() < 0.3 {
		picked = append(picked, picked[0])
	}
	return picked
}

// roundMode 让有新日记的开场者优先聊最近的经历，其余轮次一半聊工作感受、一半自由闲聊。
func roundMode(trigger string, opener Member, random func() float64) string {
	switch {
	case trigger == "welcome":
		return "free"
	case opener.LatestSummaryAt > opener.LastSpokeAt:
		return "work"
	case random() < 0.5:
		return "free"
	default:
		return "work"
	}
}

func chatTopics() ([]string, error) {
	text, err := promptText("chat_topics")
	if err != nil {
		return nil, err
	}
	topics := []string{}
	for _, line := range strings.Split(text, "\n") {
		if topic, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok && strings.TrimSpace(topic) != "" {
			topics = append(topics, strings.TrimSpace(topic))
		}
	}
	if len(topics) == 0 {
		return nil, fmt.Errorf("闲聊话头清单为空")
	}
	return topics, nil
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
	sequence := planRound(members, lastSpeaker, welcome, s.random)
	if len(sequence) < 2 {
		return s.finishRound(ctx, round, state, newest, active, "", fmt.Errorf("至少需要两名成员才能聊天"), 0)
	}
	mode, topic := roundMode(round.Trigger, sequence[0], s.random), ""
	if mode == "free" {
		topics, err := chatTopics()
		if err != nil {
			return s.finishRound(ctx, round, state, newest, active, "", err, 0)
		}
		topic = topics[min(int(s.random()*float64(len(topics))), len(topics)-1)]
	}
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
		cue := chatCue{situation: "reply", mode: mode, maxBubbles: chatMaxBubbles}
		if i == 0 {
			cue.situation, cue.topic = "opening", topic
			if round.Trigger == "welcome" {
				cue.situation, cue.topic = "welcome", ""
			}
		}
		count, err := s.speak(ctx, round, member, names, cue)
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
			// 具体原因留在成员资料和轮次错误里；群里只放一句提示，也不会进入后续发言的上下文。
			reason := firstRunes(s.redact(err.Error()), 200)
			if _, saveErr := s.store.db.ExecContext(ctx, `UPDATE members SET offline_reason=? WHERE member_key=?`, reason, member.Key); saveErr != nil {
				failures = append(failures, saveErr)
				break
			}
			if _, saveErr := s.store.insertMessage(ctx, round.ID, "system", member.Key, memberName(member)+"掉线了，原因可在成员资料里查看", ""); saveErr != nil {
				failures = append(failures, saveErr)
				break
			}
			continue
		}
		bubbles += count
		success++
		lastSpeaker = member.Key
	}
	return s.finishRound(ctx, round, state, newest, active, sequence[0].Key, errors.Join(failures...), success)
}

func memberName(m Member) string {
	if m.Nickname != "" {
		return m.Nickname
	}
	return m.DisplayName
}

// chatLines 用自然对话行而不是对象数组，减少模型模仿输入 JSON 结构，
// 同时过滤掉线、画图失败等带成员的系统运行提示。
func chatLines(messages []ChatMessage, names map[string]string) []string {
	lines := make([]string, 0, len(messages))
	for _, m := range messages {
		switch {
		case m.Kind == "text" || m.Kind == "image":
			lines = append(lines, names[m.MemberKey]+"："+m.Content)
		case m.Kind == "system" && m.MemberKey == "":
			lines = append(lines, "【"+m.Content+"】")
		}
	}
	return lines
}

// chatDiary 是日记在群聊里的精简形态，去掉会话键、轮次号等对聊天无意义的字段。
type chatDiary struct {
	Goal     string      `json:"goal"`
	Progress string      `json:"progress"`
	Stuck    string      `json:"stuck,omitempty"`
	Mood     string      `json:"mood"`
	Outcome  string      `json:"outcome"`
	Roasts   []chatQuote `json:"roasts,omitempty"`
	Praises  []chatQuote `json:"praises,omitempty"`
}
type chatQuote struct {
	Quote string `json:"quote"`
	Why   string `json:"why"`
}

func chatDiaries(summaries []Summary) []chatDiary {
	quotes := func(items []SummaryQuote) []chatQuote {
		result := make([]chatQuote, 0, len(items))
		for _, item := range items {
			result = append(result, chatQuote{Quote: item.Quote, Why: item.Why})
		}
		return result
	}
	diaries := make([]chatDiary, 0, len(summaries))
	for _, summary := range summaries {
		c := summary.Content
		diaries = append(diaries, chatDiary{Goal: c.Goal, Progress: c.Progress, Stuck: c.Stuck, Mood: c.Mood, Outcome: c.Outcome, Roasts: quotes(c.Roasts), Praises: quotes(c.Praises)})
	}
	return diaries
}

// parseSpeech 接受两种约定格式：不配图时直接输出发言（每行一条气泡），配图时输出 JSON 对象。
func parseSpeech(text string) (speech, error) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "```") {
		content := speech{Messages: []string{}}
		for _, line := range strings.Split(trimmed, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				content.Messages = append(content.Messages, line)
			}
		}
		return content, nil
	}
	var content speech
	return content, ParseOutput(text, &content)
}

func (s *Service) speak(ctx context.Context, round ChatRound, member Member, names map[string]string, cue chatCue) (int, error) {
	diaries := []chatDiary{}
	if cue.mode == "work" {
		summaries, err := s.store.memberSummaries(ctx, member.Key, 3)
		if err != nil {
			return 0, err
		}
		diaries = chatDiaries(summaries)
	}
	messages, err := s.store.queryMessages(ctx, `1=1 ORDER BY id DESC LIMIT 20`)
	if err != nil {
		return 0, err
	}
	slices.Reverse(messages)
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
	others := []string{}
	for key, name := range names {
		if key != member.Key && name != "" {
			others = append(others, name)
		}
	}
	slices.Sort(others)
	payload := map[string]any{"self": memberName(member), "members": others, "mode": cue.mode, "situation": cue.situation, "messages": chatLines(messages, names), "imagePolicy": policy, "maxBubbles": cue.maxBubbles}
	if cue.mode == "work" {
		payload["diaries"] = diaries
	}
	if cue.topic != "" {
		payload["topic"] = cue.topic
	}
	input, err := json.Marshal(payload)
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
	result, err := s.text(ctx, TextRequest{Model: member.TopModel, System: system, Input: s.redact(string(input)), APIType: "insights_chat", ReasoningEffort: "high", TimeoutSecs: 120, MaxTokens: 2048})
	if err != nil {
		if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			err = errors.Join(err, s.store.releaseChatCall(context.WithoutCancel(ctx), round.ID, reservedAt))
		}
		return 0, err
	}
	content, err := parseSpeech(s.redact(result.Text))
	if err != nil {
		return 0, err
	}
	if len(content.Messages) < 1 || len(content.Messages) > cue.maxBubbles {
		return 0, fmt.Errorf("发言气泡数量应为 1–%d 条，实际 %d 条", cue.maxBubbles, len(content.Messages))
	}
	for _, message := range content.Messages {
		if strings.TrimSpace(message) == "" || utf8.RuneCountInString(message) > chatMessageRuneLimit {
			return 0, fmt.Errorf("发言为空或超过 %d 字", chatMessageRuneLimit)
		}
	}
	var imageErr error
	if content.Image != nil {
		if policy == "none" {
			content.Image = nil
		} else if strings.TrimSpace(content.Image.Prompt) == "" || utf8.RuneCountInString(content.Image.Prompt) > 200 || utf8.RuneCountInString(content.Image.Caption) > 30 {
			// 配图描述不合格只放弃配图，发言本身照常发出。
			imageErr = fmt.Errorf("配图描述或配文长度无效，已跳过配图")
			content.Image = nil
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
	return len(content.Messages), imageErr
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
	reservedAt := time.Now()
	err = s.store.reserveChatCall(ctx, round.ID, s.settings().GroupChat.DailyCallLimit, reservedAt)
	var generated ImageResult
	if err == nil {
		generated, err = s.image(ctx, image.Prompt+"\n画面中不出现文字、水印、真实人物、密钥或代码。")
		if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			err = errors.Join(err, s.store.releaseChatCall(context.WithoutCancel(ctx), round.ID, reservedAt))
		}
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
