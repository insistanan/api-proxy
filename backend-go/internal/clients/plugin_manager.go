package clients

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"insistanan/api-proxy/internal/clients/plugins"
	"insistanan/api-proxy/internal/infra/config"
)

type pluginTask struct {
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

// RegisterPlugins 长任务脱离浏览器连接，以稳定任务 ID 查询和取消；停机取消并等待。
func RegisterPlugins(group *gin.RouterGroup, cfg *config.ConfigManager) func() error {
	service := plugins.New(cfg)
	ctx, stop := context.WithCancel(context.Background())
	var mu sync.Mutex
	var workers sync.WaitGroup
	tasks := map[string]*pluginTask{}
	closed := false
	start := func(c *gin.Context, agent, profile, operation string, runtime bool, run func(context.Context) (plugins.Outcome, error)) {
		mu.Lock()
		if closed {
			mu.Unlock()
			c.JSON(503, gin.H{"error": "插件管理器正在退出"})
			return
		}
		for _, task := range tasks {
			if task.Agent == agent && task.State == "running" {
				mu.Unlock()
				c.JSON(409, gin.H{"error": "该客户端已有插件任务，请先查看任务状态"})
				return
			}
		}
		if len(tasks) >= 64 {
			var oldest *pluginTask
			for _, task := range tasks {
				if task.State != "running" && (oldest == nil || task.Started < oldest.Started) {
					oldest = task
				}
			}
			if oldest == nil {
				mu.Unlock()
				c.JSON(429, gin.H{"error": "插件任务过多"})
				return
			}
			delete(tasks, oldest.ID)
		}
		taskCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
		task := &pluginTask{ID: uuid.NewString(), Agent: agent, Profile: profile, Operation: operation, Runtime: runtime, State: "running", Started: time.Now().UnixMilli(), cancel: cancel}
		tasks[task.ID] = task
		workers.Add(1)
		snapshot := *task
		mu.Unlock()
		go func() {
			defer workers.Done()
			defer cancel()
			outcome, err := func() (outcome plugins.Outcome, err error) {
				defer func() {
					if recovered := recover(); recovered != nil {
						outcome.Committed = true
						err = fmt.Errorf("插件任务异常，请核对原生状态: %v", recovered)
					}
				}()
				return run(taskCtx)
			}()
			mu.Lock()
			defer mu.Unlock()
			task.Message = outcome.Message
			task.Committed = outcome.Committed
			task.Application = outcome.Application
			task.NativeRequestID = outcome.NativeRequestID
			if err != nil {
				task.State = "failed"
				task.Error = err.Error()
				if errors.Is(taskCtx.Err(), context.Canceled) {
					task.State = "cancelled"
				}
			} else {
				task.State = "complete"
			}
		}()
		c.JSON(202, snapshot)
	}
	group.GET("/plugins", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if c.Query("runtime") == "true" {
			if c.Query("agent") != "dsh" {
				c.JSON(400, gin.H{"error": "仅 DSH 支持运行实例"})
				return
			}
			listing, err := service.ListRuntime(c.Request.Context())
			if err != nil {
				c.JSON(400, gin.H{"error": err.Error()})
				return
			}
			c.JSON(200, listing)
			return
		}
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if err != nil || offset < 0 || offset > 100000 {
			c.JSON(400, gin.H{"error": "插件分页偏移无效"})
			return
		}
		listing, err := service.List(c.Request.Context(), c.Query("agent"), c.Query("profile"), c.Query("discover") == "true", c.Query("q"), offset)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, listing)
	})
	group.POST("/plugins/actions", func(c *gin.Context) {
		var action plugins.Action
		if err := c.ShouldBindJSON(&action); err != nil {
			c.JSON(400, gin.H{"error": "插件操作参数无效"})
			return
		}
		start(c, action.Agent, action.Profile, action.Operation, action.Runtime, func(ctx context.Context) (plugins.Outcome, error) { return service.Execute(ctx, action) })
	})
	group.POST("/plugins/markets", func(c *gin.Context) {
		var request struct{ Agent, Profile, Operation, Source, Revision string }
		if err := c.ShouldBindJSON(&request); err != nil {
			c.JSON(400, gin.H{"error": "市场参数无效"})
			return
		}
		start(c, request.Agent, request.Profile, "market-"+request.Operation, false, func(ctx context.Context) (plugins.Outcome, error) {
			return service.Market(ctx, request.Agent, request.Profile, request.Operation, request.Source, request.Revision)
		})
	})
	group.POST("/plugins/runtime/connect", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var request struct {
			Address string `json:"address"`
			Token   string `json:"token"`
		}
		if err := c.ShouldBindJSON(&request); err != nil {
			c.JSON(400, gin.H{"error": "连接参数无效"})
			return
		}
		status, err := service.ConnectRuntime(c.Request.Context(), "", request.Address, request.Token)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, status)
	})
	group.DELETE("/plugins/runtime", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if err := service.DisconnectRuntime(c.Query("id")); err != nil {
			c.JSON(409, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"message": "已清除运行实例连接凭据"})
	})
	group.GET("/plugins/runtime/versions", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		result, err := service.RuntimeVersions(c.Request.Context(), c.Query("name"), c.Query("id"))
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
	})
	group.GET("/plugins/tasks", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		mu.Lock()
		defer mu.Unlock()
		result := []pluginTask{}
		for _, task := range tasks {
			if c.Query("agent") == "" || task.Agent == c.Query("agent") {
				result = append(result, *task)
			}
		}
		c.JSON(200, gin.H{"tasks": result})
	})
	group.DELETE("/plugins/tasks/:id", func(c *gin.Context) {
		mu.Lock()
		defer mu.Unlock()
		task := tasks[c.Param("id")]
		if task == nil {
			c.JSON(404, gin.H{"error": "任务不存在"})
			return
		}
		if task.State == "running" {
			task.cancel()
		}
		c.JSON(200, gin.H{"message": "已请求停止；包操作可能已部分生效，请刷新核对"})
	})
	return func() error {
		mu.Lock()
		closed = true
		stop()
		mu.Unlock()
		workers.Wait()
		service.CloseRuntimes()
		return nil
	}
}
