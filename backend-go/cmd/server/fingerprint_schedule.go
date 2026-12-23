package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"sync"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/management/modelfingerprint"
)

type fingerprintScheduleStatus struct {
	Running   bool   `json:"running"`
	LastRunAt int64  `json:"lastRunAt"`
	NextRunAt int64  `json:"nextRunAt"`
	LastError string `json:"lastError"`
	Checked   int    `json:"checked"`
}

type fingerprintScheduleWorker struct {
	app     *app
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}
	mu      sync.RWMutex
	status  fingerprintScheduleStatus
	lastRun time.Time
}

func (a *app) initFingerprintJobs() {
	if a.management.fingerprintJobs != nil {
		return
	}
	a.management.fingerprintService = modelfingerprint.New(a.infra.cfgManager)
	a.management.fingerprintJobs = modelfingerprint.NewJobs(a.management.fingerprintService, ".config/model-fingerprint/tasks", a.saveFingerprintTestRecord)
	a.registerWorker("指纹检测任务", a.management.fingerprintJobs.Close)
}

func (a *app) saveFingerprintTestRecord(task modelfingerprint.Task) error {
	target := task.Target
	if target == nil {
		return fmt.Errorf("指纹检测结果缺少目标")
	}
	protocol := target.EntryProtocol
	if protocol == "" {
		located, ok := a.infra.cfgManager.FindChannelByID(target.ChannelID)
		if !ok {
			return fmt.Errorf("指纹检测结果对应的渠道已不存在")
		}
		protocol = located.Kind
	}
	source := target.Source
	if source == "" {
		source = "manual"
	}
	status := task.Status
	switch status {
	case "completed":
		status = "passed"
	case "loading", "running":
		status = "running"
	case "cancelled":
	default:
		status = "error"
	}
	var analysis json.RawMessage
	if task.Analysis != nil {
		encoded, err := json.Marshal(task.Analysis)
		if err != nil {
			return fmt.Errorf("编码指纹检测结果失败: %w", err)
		}
		analysis = encoded
	}
	_, err := a.management.modelTests.Save(context.Background(), modelcatalog.TestRecord{
		Protocol: protocol, ChannelID: target.ChannelID, Model: target.Model, Effort: target.Effort,
		Kind: "fingerprint", Status: status, Analysis: analysis, Detail: task.Error, TaskID: task.ID, Source: source,
	})
	return err
}

func (a *app) startFingerprintSchedule() {
	ctx, cancel := context.WithCancel(context.Background())
	w := &fingerprintScheduleWorker{app: a, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{}), lastRun: time.Now()}
	a.management.fingerprintSchedule = w
	a.registerWorker("自动模型指纹检测", func() error { cancel(); <-w.done; return nil })
	go w.run()
}

func (a *app) wakeSchedules() {
	if a.insights.insightsService != nil {
		a.insights.insightsService.Wake()
	}
	if a.insights.insightsExtractor != nil {
		a.insights.insightsExtractor.Wake()
	}
	if a.management.fingerprintSchedule != nil {
		select {
		case a.management.fingerprintSchedule.wake <- struct{}{}:
		default:
		}
	}
}

func (w *fingerprintScheduleWorker) snapshot() fingerprintScheduleStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	status := w.status
	settings := w.app.infra.cfgManager.GetScheduleSettings().Fingerprint
	if settings.Enabled && len(settings.Protocols) > 0 {
		status.NextRunAt = w.lastRun.Add(time.Duration(settings.IntervalMinutes) * time.Minute).UnixMilli()
	}
	return status
}

func (a *app) getFingerprintScheduleStatus(c *common.Context) {
	if a.management.fingerprintSchedule == nil {
		c.JSON(503, map[string]any{"error": "自动指纹检测尚未启动"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, a.management.fingerprintSchedule.snapshot())
}

func (w *fingerprintScheduleWorker) run() {
	defer close(w.done)
	for {
		settings := w.app.infra.cfgManager.GetScheduleSettings().Fingerprint
		w.mu.RLock()
		lastRun := w.lastRun
		w.mu.RUnlock()
		if settings.Enabled && len(settings.Protocols) > 0 && time.Since(lastRun) >= time.Duration(settings.IntervalMinutes)*time.Minute {
			w.mu.Lock()
			w.status.Running = true
			w.mu.Unlock()
			checked, err := w.runOnce(settings)
			lastRun = time.Now()
			w.mu.Lock()
			w.lastRun = lastRun
			w.status.Running, w.status.LastRunAt, w.status.Checked = false, lastRun.UnixMilli(), checked
			w.status.LastError = ""
			if err != nil {
				w.status.LastError = err.Error()
			}
			w.mu.Unlock()
			if err != nil {
				log.Printf("[Fingerprint-Schedule] 定时指纹检测失败: %v", err)
			}
			continue
		}
		wait := time.Hour
		if settings.Enabled && len(settings.Protocols) > 0 {
			wait = max(time.Second, time.Until(lastRun.Add(time.Duration(settings.IntervalMinutes)*time.Minute)))
		}
		timer := time.NewTimer(wait)
		select {
		case <-w.ctx.Done():
			timer.Stop()
			return
		case <-w.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (w *fingerprintScheduleWorker) runOnce(settings config.FingerprintSchedule) (int, error) {
	var failures []error
	checked := 0
	for _, protocol := range settings.Protocols {
		if err := w.ctx.Err(); err != nil {
			return checked, err
		}
		rows, err := w.rankedModels(protocol)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s 模型排名读取失败: %w", protocol, err))
			continue
		}
		for _, row := range rows[:min(settings.TopN, len(rows))] {
			if err := w.ctx.Err(); err != nil {
				return checked, err
			}
			current := w.app.infra.cfgManager.GetScheduleSettings().Fingerprint
			if !current.Enabled {
				return checked, errors.Join(failures...)
			}
			if !slices.Contains(current.Protocols, protocol) {
				break
			}
			located, ok, err := w.app.infra.cfgManager.FindChannelByIDForKind(protocol, row.ChannelID)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if !ok || located.Upstream.Status != config.ChannelStatusActive || located.Upstream.BuiltinProvider != "" {
				continue
			}
			urls := located.Upstream.GetConfiguredBaseURLs()
			urlIndex := -1
			for index, address := range urls {
				if !slices.Contains(located.Upstream.DisabledBaseURLs, address) {
					urlIndex = index
					break
				}
			}
			keyIndex := -1
			for index, key := range located.Upstream.APIKeys {
				if key != "" && !slices.Contains(located.Upstream.DisabledAPIKeys, key) {
					keyIndex = index
					break
				}
			}
			if urlIndex < 0 || keyIndex < 0 {
				failures = append(failures, fmt.Errorf("%s/%s 没有可用的上游地址或密钥", protocol, row.ChannelID))
				continue
			}
			target, err := w.app.management.fingerprintService.Prepare(row.ChannelID, modelfingerprint.Request{Model: row.Model, URLIndex: urlIndex, KeyIndex: keyIndex})
			if err != nil {
				failures = append(failures, fmt.Errorf("%s/%s/%s 检测准备失败: %w", protocol, row.ChannelID, row.Model, err))
				continue
			}
			target.EntryProtocol = protocol
			target.Source = "scheduled"
			task, err := w.app.management.fingerprintJobs.Start(target)
			if err != nil {
				failures = append(failures, fmt.Errorf("%s/%s/%s 启动指纹检测失败: %w", protocol, row.ChannelID, row.Model, err))
				continue
			}
			checked++
			if err := w.waitTask(row.ChannelID, task.ID); err != nil {
				failures = append(failures, fmt.Errorf("%s/%s/%s: %w", protocol, row.ChannelID, row.Model, err))
			}
		}
	}
	return checked, errors.Join(failures...)
}

func (w *fingerprintScheduleWorker) waitTask(channelID, taskID string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		task, err := w.app.management.fingerprintJobs.Latest(channelID)
		if err != nil {
			return err
		}
		if task == nil {
			return fmt.Errorf("指纹任务结果丢失")
		}
		if task.ID != taskID {
			return fmt.Errorf("指纹任务已被新的检测替换")
		}
		switch task.Status {
		case "completed":
			return nil
		case "failed", "cancelled", "interrupted":
			return fmt.Errorf("指纹任务%s: %s", task.Status, task.Error)
		}
		select {
		case <-w.ctx.Done():
			return w.ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *fingerprintScheduleWorker) rankedModels(protocol string) ([]availability.Row, error) {
	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Second)
	defer cancel()
	upstreams, _, err := w.app.infra.cfgManager.GetChannelConfig(protocol)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	aggregates, err := w.app.storage.logStore.QueryAvailability(ctx, protocol, now)
	if err != nil {
		return nil, err
	}
	records, err := w.app.management.modelTests.List(ctx, protocol)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		aggregates = append(aggregates, availability.Aggregate{ChannelID: record.ChannelID, Model: record.Model})
	}
	rows := availability.BuildRows(upstreams, aggregates, w.app.infra.cfgManager.UpstreamCooldowns(), now)
	period := func(row availability.Row) int {
		if row.Recent.Eligible() > 0 {
			return 0
		}
		if row.Eligible() > 0 {
			return 1
		}
		return 2
	}
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i], rows[j]
		lp, rp := period(left), period(right)
		if lp != rp {
			return lp < rp
		}
		lc, rc := left.Counts, right.Counts
		if lp == 0 {
			lc, rc = left.Recent, right.Recent
		}
		lt, rt := lc.Eligible(), rc.Eligible()
		if lt > 0 && rt > 0 {
			lr, rr := float64(lc.Success)/float64(lt), float64(rc.Success)/float64(rt)
			if lr != rr {
				return lr > rr
			}
			if lt != rt {
				return lt > rt
			}
		}
		return left.LastSeen > right.LastSeen
	})
	return rows, nil
}
