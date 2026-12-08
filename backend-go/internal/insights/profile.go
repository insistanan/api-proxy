package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"strings"
	"time"
	"unicode/utf8"
)

type Profile struct {
	Content          string `json:"content"`
	ReportCount      int    `json:"reportCount"`
	AvailableReports int    `json:"availableReports"`
	Model            string `json:"model"`
	Status           string `json:"status"`
	Error            string `json:"error"`
	UpdatedAt        int64  `json:"updatedAt"`
}

func (s *Store) Profile(ctx context.Context) (Profile, error) {
	var profile Profile
	err := s.db.QueryRowContext(ctx, `SELECT content,report_count,model,status,error,updated_at FROM profile WHERE singleton=1`).Scan(&profile.Content, &profile.ReportCount, &profile.Model, &profile.Status, &profile.Error, &profile.UpdatedAt)
	if err != nil && err != sql.ErrNoRows {
		return profile, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM review_reports r JOIN sessions s USING(session_key) WHERE s.subagent=0`).Scan(&profile.AvailableReports)
	return profile, err
}
func (s *Service) QueueProfile(ctx context.Context) error {
	profile, err := s.store.Profile(ctx)
	if err != nil {
		return err
	}
	if profile.AvailableReports == 0 {
		return fmt.Errorf("%w: 还没有复盘报告", ErrInvalidInput)
	}
	result, err := s.store.db.ExecContext(ctx, `INSERT INTO profile(singleton,status) VALUES(1,'pending') ON CONFLICT(singleton) DO UPDATE SET status='pending',error='' WHERE profile.status NOT IN ('pending','running')`)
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
	s.wake(wakeReview)
	return nil
}

func (s *Service) runProfileJob(ctx context.Context) error {
	profile, err := s.store.Profile(ctx)
	if err != nil {
		return err
	}
	// 自动生成只在从未失败的状态下触发；失败后需要手动重试，避免每轮调度反复调用模型。
	claimFrom := `'pending'`
	if profile.Status != "pending" {
		if !s.settings().Review.AutoEnabled || profile.AvailableReports < 7 || (profile.Content != "" && profile.AvailableReports-profile.ReportCount < 5) {
			return nil
		}
		claimFrom = `'','completed','interrupted'`
	}
	result, err := s.store.db.ExecContext(ctx, `INSERT INTO profile(singleton,status) VALUES(1,'running') ON CONFLICT(singleton) DO UPDATE SET status='running',error='' WHERE profile.status IN (`+claimFrom+`)`)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return err
	}
	err = s.generateProfile(ctx, profile)
	if err != nil {
		status := "failed"
		if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			status = "pending"
		}
		if ctx.Err() != nil {
			status = "interrupted"
		}
		_, saveErr := s.store.db.ExecContext(context.WithoutCancel(ctx), `UPDATE profile SET status=?,error=? WHERE singleton=1 AND status='running'`, status, s.redact(err.Error()))
		if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			return saveErr
		}
		err = errors.Join(err, saveErr)
	}
	return err
}

func (s *Service) generateProfile(ctx context.Context, previous Profile) error {
	rows, err := s.store.db.QueryContext(ctx, `SELECT r.report_json FROM review_reports r JOIN sessions s USING(session_key) WHERE s.subagent=0 ORDER BY r.created_at DESC LIMIT 30`)
	if err != nil {
		return err
	}
	type category struct {
		Count    int          `json:"count"`
		Examples []ReviewItem `json:"examples"`
	}
	categories := map[string]*category{}
	strengths := []string{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		var report ReviewContent
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			rows.Close()
			return err
		}
		strengths = append(strengths, report.Strengths...)
		for _, item := range report.Items {
			if categories[item.Category] == nil {
				categories[item.Category] = &category{Examples: []ReviewItem{}}
			}
			entry := categories[item.Category]
			entry.Count++
			if len(entry.Examples) < 3 {
				entry.Examples = append(entry.Examples, item)
			}
		}
	}
	err = rows.Err()
	closeErr := rows.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	input, err := json.Marshal(map[string]any{"categories": categories, "strengths": strengths, "previous": previous.Content})
	if err != nil {
		return err
	}
	selection := ModelSelection{Model: s.settings().Review.Model}
	if selection.Model == "" {
		selection, err = s.selectModel(ctx)
		if err != nil {
			return err
		}
	}
	system, err := promptText("profile")
	if err != nil {
		return err
	}
	result, err := s.text(ctx, TextRequest{Model: selection.Model, Kind: selection.Kind, System: system, Input: s.redact(string(input)), APIType: "insights_profile", ReasoningEffort: "high", TimeoutSecs: 300, MaxTokens: 8192})
	if err != nil {
		return err
	}
	content := strings.TrimSpace(s.redact(result.Text))
	if content == "" || utf8.RuneCountInString(content) > 6000 {
		return fmt.Errorf("画像为空或超过 6000 字")
	}
	_, err = s.store.db.ExecContext(ctx, `UPDATE profile SET content=?,report_count=?,model=?,status='completed',error='',updated_at=? WHERE singleton=1 AND status='running'`, content, previous.AvailableReports, result.Model, time.Now().UnixMilli())
	return err
}
