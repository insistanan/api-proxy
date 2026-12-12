package insights

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type chatSchedule struct {
	Enabled                        bool
	NextAt, ActiveUntil, SummaryAt int64
	ActiveRounds                   int
	Welcome, LastOpener            string
}

func (s *Store) chatSchedule(ctx context.Context) (chatSchedule, error) {
	state := chatSchedule{}
	rows, err := s.db.QueryContext(ctx, `SELECT key,value FROM meta WHERE key LIKE 'chat\_%' ESCAPE '\'`)
	if err != nil {
		return state, err
	}
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var key, value string
		if err := row.Scan(&key, &value); err != nil {
			return err
		}
		switch key {
		case "chat_enabled":
			state.Enabled = value == "1"
		case "chat_welcome_member":
			state.Welcome, _, _ = strings.Cut(value, ",")
		case "chat_last_opener":
			state.LastOpener = value
		case "chat_next_round_at", "chat_active_until", "chat_active_rounds", "chat_summary_at":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return fmt.Errorf("群聊调度状态 %s 无效", key)
			}
			switch key {
			case "chat_next_round_at":
				state.NextAt = n
			case "chat_active_until":
				state.ActiveUntil = n
			case "chat_active_rounds":
				state.ActiveRounds = int(n)
			case "chat_summary_at":
				state.SummaryAt = n
			}
		}
		return nil
	})
	return state, err
}
func nextRoundAt(now time.Time, minutes int, active bool, random float64) int64 {
	return scheduledRoundAt(now, minutes, active, random, config.DefaultScheduleSettings())
}
func scheduledRoundAt(now time.Time, minutes int, active bool, random float64, schedule config.ScheduleSettings) int64 {
	if active {
		minutes = schedule.ChatActiveMinutes
	}
	jitter := float64(schedule.ChatJitterPercent) / 100
	return now.Add(time.Duration(float64(time.Duration(minutes)*time.Minute) * (1 - jitter + 2*jitter*random))).UnixMilli()
}

// runChatJobs 负责群聊开关切换、成员同步和摘要、人设、头像三类后台任务。
func (s *Service) runChatJobs(ctx context.Context) error {
	state, err := s.store.chatSchedule(ctx)
	if err != nil {
		return err
	}
	if !s.settings().GroupChat.Enabled {
		if !state.Enabled {
			return nil
		}
		_, err := s.store.db.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES('chat_enabled','0') ON CONFLICT(key) DO UPDATE SET value='0'`)
		return err
	}
	if !state.Enabled {
		if err := s.enableChat(ctx); err != nil {
			return err
		}
	}
	if err := s.syncMembers(ctx); err != nil {
		return err
	}
	if err := s.scheduleSummaries(ctx, !state.Enabled); err != nil {
		return err
	}
	if err := s.runChatJob(ctx, "summary", s.generateSummary); err != nil {
		return err
	}
	if err := s.schedulePersonas(ctx); err != nil {
		return err
	}
	if err := s.runChatJob(ctx, "persona", s.generatePersona); err != nil {
		return err
	}
	return s.runChatJob(ctx, "avatar", s.generateAvatar)
}

func (s *Service) enableChat(ctx context.Context) error {
	if err := sqlitedb.WithWriteTx(ctx, s.store.db, "Insights", func(tx *sql.Tx) error {
		now := time.Now()
		for key, value := range map[string]string{"chat_enabled": "1", "chat_active_until": fmt.Sprint(now.Add(time.Duration(s.schedule().ChatActiveWindowMinutes) * time.Minute).UnixMilli()), "chat_active_rounds": "0", "chat_next_round_at": "0", "chat_materials_since": fmt.Sprint(now.UnixMilli())} {
			if err := writeMeta(ctx, tx, key, value); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.Wake()
	return nil
}

// runChatSpeech 按调度状态创建并执行群聊发言轮次，与后台素材任务互不阻塞。
func (s *Service) runChatSpeech(ctx context.Context) error {
	settings := s.settings().GroupChat
	state, err := s.store.chatSchedule(ctx)
	if err != nil {
		return err
	}
	if !settings.Enabled || !state.Enabled {
		return nil
	}
	now := time.Now()
	active := state.ActiveUntil > now.UnixMilli() && state.ActiveRounds < s.schedule().ChatActiveRounds
	var newest int64
	if err := s.store.db.QueryRowContext(ctx, `SELECT COALESCE(max(updated_at),0) FROM summaries WHERE status='completed'`).Scan(&newest); err != nil {
		return err
	}
	if state.Welcome != "" || (settings.TimedSpeech && state.NextAt <= now.UnixMilli() && (active || newest > state.SummaryAt || s.schedule().ChatAwaySpeech)) {
		trigger := "timed"
		if state.Welcome != "" {
			trigger = "welcome"
		}
		if _, err := s.store.enqueueRound(ctx, trigger, settings.DailyCallLimit, now); err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrDailyLimit) && !errors.Is(err, ErrInvalidInput) {
			return err
		}
	}
	return s.runRound(ctx, state, newest, active)
}

// enqueueWelcome 把新成员追加到待欢迎队列，避免连续入群时后者覆盖前者。
func enqueueWelcome(queue, key string) string {
	if queue == "" {
		return key
	}
	return queue + "," + key
}

func dequeueWelcome(queue, key string) string {
	rest := []string{}
	removed := false
	for _, item := range strings.Split(queue, ",") {
		switch {
		case item == "":
		case item == key && !removed:
			removed = true
		default:
			rest = append(rest, item)
		}
	}
	return strings.Join(rest, ",")
}
func (s *Service) finishRound(ctx context.Context, round ChatRound, state chatSchedule, newest int64, active bool, opener string, runErr error, success int) error {
	status, message := "completed", ""
	if success == 0 {
		status = "failed"
		if errors.Is(runErr, upstreamcontrol.ErrBackgroundBusy) {
			status = "pending"
		}
	}
	if runErr != nil {
		message = s.redact(runErr.Error())
	}
	if ctx.Err() != nil {
		status = "interrupted"
	}
	ctx = context.WithoutCancel(ctx)
	return sqlitedb.WithWriteTx(ctx, s.store.db, "Insights", func(tx *sql.Tx) error {
		now := time.Now()
		if _, err := tx.ExecContext(ctx, `UPDATE chat_rounds SET status=?,error=?,finished_at=? WHERE round_id=? AND status='running'`, status, message, now.UnixMilli(), round.ID); err != nil {
			return err
		}
		values := map[string]string{"chat_next_round_at": fmt.Sprint(scheduledRoundAt(now, s.settings().GroupChat.IntervalMinutes, active, s.random(), s.schedule()))}
		// 没有任何成员发言成功时，新日记仍算未聊过，活跃期轮次也不消耗。
		if success > 0 {
			values["chat_summary_at"], values["chat_last_opener"] = fmt.Sprint(newest), opener
			if active {
				values["chat_active_rounds"] = fmt.Sprint(state.ActiveRounds + 1)
			}
		}
		if round.Trigger == "welcome" && status != "pending" {
			queue, err := readMeta(ctx, tx, "chat_welcome_member")
			if err != nil {
				return err
			}
			values["chat_welcome_member"] = dequeueWelcome(queue, state.Welcome)
		}
		for key, value := range values {
			if err := writeMeta(ctx, tx, key, value); err != nil {
				return err
			}
		}
		return nil
	})
}
