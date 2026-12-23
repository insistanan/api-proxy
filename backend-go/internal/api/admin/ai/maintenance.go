package ai

import (
	"context"
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/management/aisearch"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// 每次只提交这轮新写入的文档。取消或失败后未完成的记录由用户手动补齐。
func (s *Service) scheduleLocked() {
	ids := s.pending
	s.pending = nil
	prefs, err := s.store.Settings(context.Background())
	var src *aisearch.Source
	if err == nil {
		src, err = s.active(prefs)
	}
	if err != nil {
		s.job = Job{Stage: "索引更新失败", Error: err.Error()}
		return
	}
	if src != nil {
		s.startLocked(action{Action: "incremental", ids: ids}, prefs)
	}
}
func (s *Service) update(ctx context.Context, scope string, items []aisearch.Item) error {
	ids, err := s.sync(ctx, scope, items, false)
	if err != nil || len(ids) == 0 {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped {
		s.pending = append(s.pending, ids...)
		if !s.job.Running {
			s.scheduleLocked()
		}
	}
	return nil
}

// 合并批量写入通知。直接调用管理接口或关闭页面也能刷新。
func (s *Service) Changed(scope string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.dirty[scope] {
		return
	}
	if s.dirty == nil {
		s.dirty = map[string]bool{}
	}
	s.dirty[scope] = true
	s.wg.Add(1)
	time.AfterFunc(350*time.Millisecond, func() {
		defer s.wg.Done()
		s.mu.Lock()
		delete(s.dirty, scope)
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return
		}
		if err := s.update(context.Background(), scope, nil); err != nil {
			detail := sensitive.RedactAuditText(err.Error())
			log.Printf("[Search] %s 更新索引失败 %s", scope, detail)
			s.mu.Lock()
			s.syncError = scope + " 索引更新失败，请刷新资料页。" + detail
			s.mu.Unlock()
		}
	})
}

func (s *Service) AfterWrite(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if s == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			response := middleware.Track(w)
			next.ServeHTTP(response, r)
			if r.Method == http.MethodGet || response.Status() >= 400 {
				return
			}
			switch middleware.RoutePattern(r) {
			case "/api/skills/content", "/api/skills/backup/latest", "/api/skills/remote/inspect", "/api/skills/updates/check", "/api/extensions/export", "/api/memos/{id}/attachments/{attachment}/open":
				return
			}
			s.Changed(scope)
		})
	}
}
