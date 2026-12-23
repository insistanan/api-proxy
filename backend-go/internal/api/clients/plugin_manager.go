package clients

import (
	"context"
	"errors"
	"strconv"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/plugins"
)

// RegisterPlugins 只适配 HTTP；后台任务与停机等待由装配层注入的管理器负责。
func RegisterPlugins(group common.Router, manager *clients.PluginManager) {
	service := manager.Service()
	start := func(c *common.Context, agent, profile, operation string, runtime bool, run func(context.Context) (plugins.Outcome, error)) {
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
			c.JSON(status, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(202, snapshot)
	}
	group.Get("/plugins", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		if c.Query("runtime") == "true" {
			if c.Query("agent") != "dsh" {
				c.JSON(400, map[string]any{"error": "仅 DSH 支持运行实例"})
				return
			}
			listing, err := service.ListRuntime(c.Request.Context())
			common.WriteJSON(c, 200, listing, err, clientBadRequest)
			return
		}
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
		if err != nil || offset < 0 || offset > 100000 {
			c.JSON(400, map[string]any{"error": "插件分页偏移无效"})
			return
		}
		listing, err := service.List(c.Request.Context(), c.Query("agent"), c.Query("profile"), c.Query("discover") == "true", c.Query("q"), offset)
		common.WriteJSON(c, 200, listing, err, clientBadRequest)
	}))
	group.Post("/plugins/actions", common.Handle(func(c *common.Context) {
		var action plugins.Action
		if !common.BindJSONOrError(c, &action, "插件操作参数无效") {
			return
		}
		start(c, action.Agent, action.Profile, action.Operation, action.Runtime, func(ctx context.Context) (plugins.Outcome, error) { return service.Execute(ctx, action) })
	}))
	group.Post("/plugins/markets", common.Handle(func(c *common.Context) {
		var request struct{ Agent, Profile, Operation, Source, Revision string }
		if !common.BindJSONOrError(c, &request, "市场参数无效") {
			return
		}
		start(c, request.Agent, request.Profile, "market-"+request.Operation, false, func(ctx context.Context) (plugins.Outcome, error) {
			return service.Market(ctx, request.Agent, request.Profile, request.Operation, request.Source, request.Revision)
		})
	}))
	group.Post("/plugins/runtime/connect", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		var request struct {
			Address string `json:"address"`
			Token   string `json:"token"`
		}
		if !common.BindJSONOrError(c, &request, "连接参数无效") {
			return
		}
		status, err := service.ConnectRuntime(c.Request.Context(), "", request.Address, request.Token)
		common.WriteJSON(c, 200, status, err, clientBadRequest)
	}))
	group.Delete("/plugins/runtime", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		if err := service.DisconnectRuntime(c.Query("id")); err != nil {
			c.JSON(409, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(200, map[string]any{"message": "已清除运行实例连接凭据"})
	}))
	group.Get("/plugins/runtime/versions", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		result, err := service.RuntimeVersions(c.Request.Context(), c.Query("name"), c.Query("id"))
		common.WriteJSON(c, 200, result, err, clientBadRequest)
	}))
	group.Get("/plugins/tasks", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		c.JSON(200, map[string]any{"tasks": manager.Tasks(c.Query("agent"))})
	}))
	group.Delete("/plugins/tasks/{id}", common.Handle(func(c *common.Context) {
		if err := manager.Cancel(c.Param("id")); err != nil {
			c.JSON(404, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(200, map[string]any{"message": "已请求停止；包操作可能已部分生效，请刷新核对"})
	}))
}
