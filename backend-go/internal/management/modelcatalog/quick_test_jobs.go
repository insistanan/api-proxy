package modelcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"insistanan/api-proxy/internal/infra/config"
)

var ErrQuickTestBusy = errors.New("该渠道的这类测试正在后台运行")
var ErrQuickTestNotFound = errors.New("后台测试不存在或已被新任务替换")
var ErrQuickTestClosed = errors.New("后台测试服务已关闭")

type QuickTestRunner func(context.Context, QuickTestPlan, QuickTestInput, func(QuickTestResult)) (QuickTestResult, error)
type quickTestRun struct {
	task   QuickTestTask
	cancel context.CancelFunc
}

type QuickTestJobs struct {
	mu      sync.Mutex
	workers sync.WaitGroup
	store   *TestStore
	runner  QuickTestRunner
	runs    map[[3]string]*quickTestRun
	closed  bool
	err     error
}

func NewQuickTestJobs(store *TestStore, runner QuickTestRunner) (*QuickTestJobs, error) {
	if err := store.initializeQuickTests(context.Background()); err != nil {
		return nil, err
	}
	return &QuickTestJobs{store: store, runner: runner, runs: make(map[[3]string]*quickTestRun)}, nil
}

func validateQuickTest(plan QuickTestPlan) error {
	if !slices.Contains(config.ChannelKinds(), plan.Protocol) || plan.ChannelID == "" || strings.TrimSpace(plan.Model) == "" || len(plan.Model) > 512 || strings.ContainsAny(plan.Model, "\r\n\x00") ||
		!slices.Contains([]string{"message", "capabilities", "reasoning"}, plan.Mode) || len(plan.Inputs) < 1 || len(plan.Inputs) > 3 {
		return ErrInvalidTestRecord
	}
	for _, input := range plan.Inputs {
		if !slices.Contains([]string{"message", "speed", "vision", "tools", "thinking", "reasoning", "images", "embeddings", "decisions"}, input.Kind) ||
			!slices.Contains([]string{"", "none", "low", "high", "xhigh", "max"}, input.Effort) || len(input.Body) > 2<<20 {
			return ErrInvalidTestRecord
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(input.Body, &body); err != nil || body == nil {
			return ErrInvalidTestRecord
		}
	}
	if plan.Mode != "capabilities" && len(plan.Inputs) != 1 {
		return ErrInvalidTestRecord
	}
	seen := map[string]bool{}
	for _, input := range plan.Inputs {
		dialogue := slices.Contains([]string{"messages", "responses", "chat", "gemini"}, plan.Protocol)
		if seen[input.Kind] {
			return ErrInvalidTestRecord
		}
		seen[input.Kind] = true
		switch plan.Mode {
		case "capabilities":
			if !dialogue || !slices.Contains([]string{"vision", "tools", "thinking"}, input.Kind) || len(input.Expected) == 0 {
				return ErrInvalidTestRecord
			}
		case "reasoning":
			if !dialogue || input.Kind != "reasoning" || len(input.Expected) == 0 {
				return ErrInvalidTestRecord
			}
		case "message":
			if dialogue && input.Kind != "message" && input.Kind != "speed" || !dialogue && input.Kind != plan.Protocol {
				return ErrInvalidTestRecord
			}
		}
	}
	return nil
}

func quickTestKey(plan QuickTestPlan) [3]string {
	return [3]string{plan.Protocol, plan.ChannelID, plan.Mode}
}

// HTTP 只提交和查看任务；工作 Context 由进程持有，断开浏览器不会取消。
func (j *QuickTestJobs) Start(plan QuickTestPlan) (*QuickTestTask, error) {
	plan.Model = strings.TrimSpace(plan.Model)
	if err := validateQuickTest(plan); err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil, ErrQuickTestClosed
	}
	key := quickTestKey(plan)
	if run := j.runs[key]; run != nil {
		return nil, ErrQuickTestBusy
	}
	if len(j.runs) >= 16 {
		return nil, fmt.Errorf("%w：后台任务达到 16 个并发上限", ErrQuickTestBusy)
	}
	now := time.Now().UnixMilli()
	run := &quickTestRun{task: QuickTestTask{ID: uuid.NewString(), Plan: plan, Status: "running", Results: []QuickTestResult{}, CreatedAt: now, UpdatedAt: now}}
	if err := j.store.saveQuickTest(context.Background(), run.task); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	run.cancel = cancel
	j.runs[key] = run
	j.workers.Add(1)
	go j.execute(ctx, run)
	return cloneQuickTask(run.task), nil
}

func cloneQuickTask(task QuickTestTask) *QuickTestTask {
	// 输入与完成结果发布后只读；仅复制会被后续进度替换的结果切片。
	task.Results = append([]QuickTestResult{}, task.Results...)
	return &task
}

func (j *QuickTestJobs) Latest(ctx context.Context, protocol, channelID, mode string) (*QuickTestTask, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if run := j.runs[[3]string{protocol, channelID, mode}]; run != nil {
		return cloneQuickTask(run.task), nil
	}
	return j.store.latestQuickTest(ctx, protocol, channelID, mode)
}

func (j *QuickTestJobs) persist(run *quickTestRun) bool {
	run.task.UpdatedAt = time.Now().UnixMilli()
	if err := j.store.saveQuickTest(context.Background(), run.task); err != nil {
		run.task.Status, run.task.Error = "failed", err.Error()
		run.cancel()
		j.err = errors.Join(j.err, err)
		return false
	}
	return true
}

func (j *QuickTestJobs) execute(ctx context.Context, run *quickTestRun) {
	defer j.workers.Done()
	defer run.cancel()
	for index, input := range run.task.Plan.Inputs {
		if ctx.Err() != nil {
			break
		}
		j.mu.Lock()
		run.task.Results = append(run.task.Results, QuickTestResult{Kind: input.Kind, Status: "running"})
		j.mu.Unlock()
		result, err := j.runner(ctx, run.task.Plan, input, func(progress QuickTestResult) {
			j.mu.Lock()
			defer j.mu.Unlock()
			if run.task.Status == "running" {
				run.task.Results[index] = progress
			}
		})
		j.mu.Lock()
		if err != nil {
			result.Status, result.Detail = "error", err.Error()
		}
		if ctx.Err() != nil {
			result.Status, result.Detail = "cancelled", "测试已停止或超时"
		}
		result.Kind = input.Kind
		run.task.Results[index] = result
		_, saveErr := j.store.Save(context.Background(), TestRecord{Protocol: run.task.Plan.Protocol, ChannelID: run.task.Plan.ChannelID,
			Model: run.task.Plan.Model, Effort: input.Effort, Kind: input.Kind, Status: result.Status, Telemetry: result.Telemetry, Detail: result.Detail})
		if saveErr != nil {
			run.task.Status, run.task.Error = "failed", saveErr.Error()
			run.cancel()
		}
		j.persist(run)
		j.mu.Unlock()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if run.task.Status == "running" {
		run.task.Status = "completed"
		if ctx.Err() != nil {
			run.task.Status, run.task.Error = "interrupted", "任务超时或服务停止"
		}
		for _, result := range run.task.Results {
			if result.Status == "error" {
				run.task.Status = "failed"
			}
		}
	}
	if j.persist(run) {
		delete(j.runs, quickTestKey(run.task.Plan))
	}
}

func (j *QuickTestJobs) Cancel(ctx context.Context, protocol, channelID, mode, id string) (*QuickTestTask, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	run := j.runs[[3]string{protocol, channelID, mode}]
	if run == nil {
		task, err := j.store.latestQuickTest(ctx, protocol, channelID, mode)
		if err != nil {
			return nil, err
		}
		if task == nil || task.ID != id {
			return nil, ErrQuickTestNotFound
		}
		return task, nil
	}
	if run.task.ID != id {
		return nil, ErrQuickTestNotFound
	}
	run.task.Status, run.task.Error = "cancelled", "测试已主动停止"
	stopQuickTestResults(&run.task)
	run.cancel()
	j.persist(run)
	return cloneQuickTask(run.task), nil
}

func (j *QuickTestJobs) Close() error {
	j.mu.Lock()
	j.closed = true
	for _, run := range j.runs {
		run.task.Status, run.task.Error = "interrupted", "服务停止，任务已中断"
		stopQuickTestResults(&run.task)
		run.cancel()
	}
	j.mu.Unlock()
	j.workers.Wait()
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.err
}

func stopQuickTestResults(task *QuickTestTask) {
	for i := range task.Results {
		if task.Results[i].Status == "running" {
			task.Results[i].Status, task.Results[i].Detail = "cancelled", task.Error
		}
	}
}
