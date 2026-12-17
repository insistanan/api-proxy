package insights

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Service struct {
	store        *Store
	text         TextCaller
	image        ImageCaller
	selectModel  ModelSelector
	schedule     func() config.ScheduleSettings
	settings     func() config.InsightsSettings
	redact       func(string) string
	random       func() float64
	mu           sync.Mutex
	cancel       context.CancelFunc
	activeID     string
	activeCancel context.CancelFunc
	workers      []workerSpec
	wakeByTarget map[wakeTarget]chan struct{}
	wg           sync.WaitGroup
	started      bool
	closed       bool
}

type wakeTarget uint8

const (
	wakeReview wakeTarget = iota
	wakeChatJobs
	wakeChatSpeech
)

type workerSpec struct {
	target wakeTarget
	name   string
	wake   chan struct{}
	run    func(context.Context) error
}

func NewService(store *Store, text TextCaller, image ImageCaller, selector ModelSelector, settings func() config.InsightsSettings, redact func(string) string) (*Service, error) {
	if store == nil || text == nil || image == nil || selector == nil || settings == nil || redact == nil {
		return nil, fmt.Errorf("对话服务缺少依赖")
	}
	tx, err := store.db.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	for _, statement := range []string{
		`UPDATE review_tasks SET status='interrupted', error='进程退出，任务未完成' WHERE status IN ('pending','running')`,
		`UPDATE jobs SET status='interrupted', error='进程退出，任务未完成' WHERE status IN ('pending','running')`,
		`UPDATE chat_rounds SET status='interrupted', error='进程退出，轮次未完成' WHERE status IN ('pending','running')`,
		`UPDATE profile SET status='interrupted', error='进程退出，画像未完成' WHERE status IN ('pending','running')`,
	} {
		if _, err := tx.Exec(statement); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	countedText := func(ctx context.Context, request TextRequest) (TextResult, error) {
		day := time.Now().Format("2006-01-02")
		result, callErr := text(ctx, request)
		if request.APIType != "insights_chat" && !errors.Is(callErr, upstreamcontrol.ErrBackgroundBusy) {
			_, saveErr := store.db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO daily_usage(day,background_calls) VALUES(?,1) ON CONFLICT(day) DO UPDATE SET background_calls=background_calls+1`, day)
			callErr = errors.Join(callErr, saveErr)
		}
		return result, callErr
	}
	svc := &Service{
		schedule:    config.DefaultScheduleSettings,
		store:       store,
		text:        countedText,
		image:       image,
		selectModel: selector,
		settings:    settings,
		redact:      redact,
		random:      rand.Float64,
	}
	svc.workers = []workerSpec{
		{target: wakeReview, name: "复盘与画像", wake: make(chan struct{}, 1), run: svc.runReviewStep},
		{target: wakeChatJobs, name: "群聊素材", wake: make(chan struct{}, 1), run: svc.runChatJobs},
		{target: wakeChatSpeech, name: "群聊发言", wake: make(chan struct{}, 1), run: svc.runChatSpeech},
	}
	svc.wakeByTarget = make(map[wakeTarget]chan struct{}, len(svc.workers))
	for _, worker := range svc.workers {
		svc.wakeByTarget[worker.target] = worker.wake
	}
	return svc, nil
}

func (s *Service) SetScheduleSettings(settings func() config.ScheduleSettings) { s.schedule = settings }

// Start 启动三条互不阻塞的后台循环：复盘与画像、群聊素材任务、群聊发言。
func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return
	}
	s.started = true
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	for _, worker := range s.workers {
		s.wg.Add(1)
		go s.loop(ctx, worker.wake, worker.name, worker.run)
	}
}
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	if s.activeCancel != nil {
		s.activeCancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

// Wake 唤醒所有循环立即检查待办，设置变更和用户操作后调用。
func (s *Service) Wake() {
	for _, worker := range s.workers {
		s.wake(worker.target)
	}
}

func (s *Service) wake(target wakeTarget) {
	ch, ok := s.wakeByTarget[target]
	if !ok {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Service) loop(ctx context.Context, wake <-chan struct{}, name string, run func(context.Context) error) {
	defer s.wg.Done()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for ctx.Err() == nil {
		if err := run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[Insights] %s处理失败: %v", name, err)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(time.Duration(s.schedule().InsightsPollSeconds) * time.Second)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-wake:
		}
	}
}

func (s *Service) runReviewStep(ctx context.Context) error {
	scheduleErr := s.scheduleReviews(ctx)
	_, reviewErr := s.runNextReview(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return errors.Join(scheduleErr, reviewErr, s.runProfileJob(ctx))
}
func (s *Service) QueueReview(ctx context.Context, key, model string) (ReviewTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ReviewTask{}, fmt.Errorf("服务正在关闭")
	}
	task, err := s.store.EnqueueReview(ctx, key, model, "manual")
	if err == nil {
		s.wake(wakeReview)
	}
	return task, err
}

func (s *Service) CancelReview(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.store.db.ExecContext(ctx, `UPDATE review_tasks SET status=CASE WHEN status='pending' THEN 'cancelled' ELSE status END,cancel_requested=CASE WHEN status='running' THEN 1 ELSE 0 END,updated_at=? WHERE task_id=? AND status IN ('pending','running')`, time.Now().UnixMilli(), id)
	if err := requireAffectedRow(result, err, ErrNotFound); err != nil {
		return err
	}
	if s.activeID == id && s.activeCancel != nil {
		s.activeCancel()
	}
	return nil
}

func (s *Service) runNextReview(ctx context.Context) (bool, error) {
	s.mu.Lock()
	task, err := s.store.claimReview(ctx)
	if err != nil {
		s.mu.Unlock()
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
			return false, nil
		}
		return false, err
	}
	callCtx, cancel := context.WithCancel(ctx)
	s.activeID, s.activeCancel = task.ID, cancel
	s.mu.Unlock()
	err = s.executeReview(callCtx, task)
	cancelled := callCtx.Err() != nil
	cancel()
	s.mu.Lock()
	s.activeID, s.activeCancel = "", nil
	s.mu.Unlock()
	if err != nil {
		status, message := "failed", s.redact(err.Error())
		if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			status, message = "pending", "等待上游空闲"
		}
		if cancelled {
			status, message = "cancelled", ""
		}
		if ctx.Err() != nil {
			status, message = "interrupted", s.redact(err.Error())
		}
		_, saveErr := s.store.db.ExecContext(context.WithoutCancel(ctx), `UPDATE review_tasks SET status=?,error=?,updated_at=? WHERE task_id=? AND status='running'`, status, message, time.Now().UnixMilli(), task.ID)
		if saveErr != nil {
			return true, errors.Join(err, saveErr)
		}
	}
	return true, nil
}

func (s *Service) scheduleReviews(ctx context.Context) error {
	settings := s.settings().Review
	if !settings.AutoEnabled {
		return nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT session_key FROM sessions s WHERE subagent=0 AND ended_at>0 AND last_at<=? AND user_turns>=5
		AND NOT EXISTS(SELECT 1 FROM review_reports r WHERE r.session_key=s.session_key)
		AND NOT EXISTS(SELECT 1 FROM review_tasks t WHERE t.session_key=s.session_key AND (t.trigger='auto' OR t.status IN ('pending','running'))) ORDER BY last_at LIMIT 200`, time.Now().Add(-time.Duration(s.schedule().ReviewIdleMinutes)*time.Minute).UnixMilli())
	if err != nil {
		return err
	}
	keys, err := sqlitedb.CollectColumn(rows, []string{})
	if err != nil {
		return err
	}
	for _, key := range keys {
		if _, err := s.store.EnqueueReview(ctx, key, "", "auto"); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return nil
}
