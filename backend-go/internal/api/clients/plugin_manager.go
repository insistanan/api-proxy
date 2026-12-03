package clients

import (
	"context"
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/plugins"
)

// RegisterPlugins 只适配 HTTP；后台任务与停机等待由装配层注入的管理器负责。
func RegisterPlugins(group *gin.RouterGroup, manager *clients.PluginManager) {
	service := manager.Service()
	start := func(c *gin.Context, agent, profile, operation string, runtime bool, run func(context.Context) (plugins.Outcome, error)) {
		snapshot, err := manager.Start(agent, profile, operation, runtime, run)
		if err != nil {
			status := 500
			switch {
			case errors.Is(err, clients.ErrPluginManagerClosed):
				status = 503
			case errors.Is(err, clients.ErrPluginTaskRunning):
				status = 409
			case errors.Is(err, clients.ErrPluginTaskCapacity):
				status = 429
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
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
		c.JSON(200, gin.H{"tasks": manager.Tasks(c.Query("agent"))})
	})
	group.DELETE("/plugins/tasks/:id", func(c *gin.Context) {
		if err := manager.Cancel(c.Param("id")); err != nil {
			c.JSON(404, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"message": "已请求停止；包操作可能已部分生效，请刷新核对"})
	})
}
