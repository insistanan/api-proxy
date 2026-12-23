package channels

import (
	"errors"
	"net/http"
	"slices"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func RegisterQuickTestRoutes(group common.Router, cfg *config.ConfigManager, jobs *modelcatalog.QuickTestJobs) {
	group.Post("/quick-tests", common.Handle(func(c *common.Context) {
		if jobs == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "后台测试尚未初始化"})
			return
		}
		var plan modelcatalog.QuickTestPlan
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
		if !common.BindJSONOrError(c, &plan, "测试参数无效") {
			return
		}
		upstreams, _, err := cfg.GetChannelConfig(plan.Protocol)
		if err != nil || !slices.ContainsFunc(upstreams, func(u config.UpstreamConfig) bool {
			return u.ID == plan.ChannelID && u.Status != config.ChannelStatusDeleted
		}) {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "测试渠道或协议不存在"})
			return
		}
		task, err := jobs.Start(plan)
		common.WriteJSON(c, http.StatusAccepted, task, err, quickTestError)
	}))
	group.Get("/quick-tests", common.Handle(func(c *common.Context) {
		if jobs == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "后台测试尚未初始化"})
			return
		}
		common.NoStore(c)
		task, err := jobs.Latest(c.Request.Context(), c.Query("protocol"), c.Query("channelId"), c.Query("mode"))
		common.WriteJSON(c, http.StatusOK, map[string]any{"task": task}, err, quickTestError)
	}))
	group.Post("/quick-tests/{id}/stop", common.Handle(func(c *common.Context) {
		if jobs == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "后台测试尚未初始化"})
			return
		}
		task, err := jobs.Cancel(c.Request.Context(), c.Query("protocol"), c.Query("channelId"), c.Query("mode"), c.Param("id"))
		common.WriteJSON(c, http.StatusOK, task, err, quickTestError)
	}))
}

func quickTestError(c *common.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, modelcatalog.ErrInvalidTestRecord):
		status = http.StatusBadRequest
	case errors.Is(err, modelcatalog.ErrQuickTestBusy):
		status = http.StatusConflict
	case errors.Is(err, modelcatalog.ErrQuickTestNotFound):
		status = http.StatusNotFound
	case errors.Is(err, modelcatalog.ErrQuickTestClosed):
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}
