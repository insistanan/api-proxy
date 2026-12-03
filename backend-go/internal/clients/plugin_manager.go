package clients

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"insistanan/api-proxy/internal/clients/plugins"
)

var (
	ErrPluginManagerClosed = errors.New("插件管理器正在退出")
	ErrPluginTaskRunning   = errors.New("该客户端已有插件任务，请先查看任务状态")
	ErrPluginTaskCapacity  = errors.New("插件任务过多")
	ErrPluginTaskNotFound  = errors.New("任务不存在")
)

// PluginTask 是后台任务的快照；取消函数仅由管理器使用。
type PluginTask struct {
	ID              string `json:"id"`
	Agent           string `json:"agent"`
	Profile         string `json:"profile"`
	Operation       string `json:"operation"`
	State           string `json:"state"`
	Message         string `json:"message"`
	Error           string `json:"error,omitempty"`
	Committed       bool   `json:"committed"`
	Started         int64  `json:"started"`
	Runtime         bool   `json:"runtime"`
	Application     string `json:"application,omitempty"`
	NativeRequestID string `json:"nativeRequestId,omitempty"`
	cancel          context.CancelFunc
}

// PluginManager 持有与浏览器连接无关的任务，关闭时取消并等待已启动的工作。
type PluginManager struct {
	service *plugins.Service
	ctx     context.Context
	stop    context.CancelFunc
	mu      sync.Mutex
	workers sync.WaitGroup
	tasks   map[string]*PluginTask
	closed  bool
}

func NewPluginManager(service *plugins.Service) *PluginManager {
	ctx, stop := context.WithCancel(context.Background())
	return &PluginManager{service: service, ctx: ctx, stop: stop, tasks: map[string]*PluginTask{}}
}

func (m *PluginManager) Service() *plugins.Service {
	return m.service
}

// Start 在锁内登记工作，再启动执行，避免与 Close 的等待交错。
func (m *PluginManager) Start(agent, profile, operation string, runtime bool, run func(context.Context) (plugins.Outcome, error)) (PluginTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return PluginTask{}, ErrPluginManagerClosed
	}
	for _, task := range m.tasks {
		if task.Agent == agent && task.State == "running" {
			return PluginTask{}, ErrPluginTaskRunning
		}
	}
	if len(m.tasks) >= 64 {
		var oldest *PluginTask
		for _, task := range m.tasks {
			if task.State != "running" && (oldest == nil || task.Started < oldest.Started) {
				oldest = task
			}
		}
		if oldest == nil {
			return PluginTask{}, ErrPluginTaskCapacity
		}
		delete(m.tasks, oldest.ID)
	}
	ctx, cancel := context.WithTimeout(m.ctx, 6*time.Minute)
	task := &PluginTask{ID: uuid.NewString(), Agent: agent, Profile: profile, Operation: operation, Runtime: runtime, State: "running", Started: time.Now().UnixMilli(), cancel: cancel}
	m.tasks[task.ID] = task
	m.workers.Add(1)
	go m.execute(ctx, task, run)
	return *task, nil
}

func (m *PluginManager) execute(ctx context.Context, task *PluginTask, run func(context.Context) (plugins.Outcome, error)) {
	defer m.workers.Done()
	defer task.cancel()
	outcome, err := func() (outcome plugins.Outcome, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				outcome.Committed = true
				err = fmt.Errorf("插件任务异常，请核对原生状态: %v", recovered)
			}
		}()
		return run(ctx)
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	task.Message = outcome.Message
	task.Committed = outcome.Committed
	task.Application = outcome.Application
	task.NativeRequestID = outcome.NativeRequestID
	if err != nil {
		task.State = "failed"
		task.Error = err.Error()
		if errors.Is(ctx.Err(), context.Canceled) {
			task.State = "cancelled"
		}
	} else {
		task.State = "complete"
	}
}

func (m *PluginManager) Tasks(agent string) []PluginTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := []PluginTask{}
	for _, task := range m.tasks {
		if agent == "" || task.Agent == agent {
			result = append(result, *task)
		}
	}
	return result
}

func (m *PluginManager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	task := m.tasks[id]
	if task == nil {
		return ErrPluginTaskNotFound
	}
	if task.State == "running" {
		task.cancel()
	}
	return nil
}

func (m *PluginManager) Close() error {
	m.mu.Lock()
	m.closed = true
	m.stop()
	m.mu.Unlock()
	m.workers.Wait()
	m.service.CloseRuntimes()
	return nil
}
