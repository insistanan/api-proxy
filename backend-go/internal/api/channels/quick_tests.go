package channels

import (
	"errors"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func RegisterQuickTestRoutes(group *gin.RouterGroup, cfg *config.ConfigManager, jobs *modelcatalog.QuickTestJobs) {
	group.POST("/quick-tests", func(c *gin.Context) {
		if jobs == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "后台测试尚未初始化"})
			return
		}
		var plan modelcatalog.QuickTestPlan
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
		if err := c.ShouldBindJSON(&plan); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "测试参数无效"})
			return
		}
		upstreams, _, err := cfg.GetChannelConfig(plan.Protocol)
		if err != nil || !slices.ContainsFunc(upstreams, func(u config.UpstreamConfig) bool {
			return u.ID == plan.ChannelID && u.Status != config.ChannelStatusDeleted
		}) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "测试渠道或协议不存在"})
			return
		}
		task, err := jobs.Start(plan)
		if err != nil {
			quickTestError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, task)
	})
	group.GET("/quick-tests", func(c *gin.Context) {
		if jobs == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "后台测试尚未初始化"})
			return
		}
		c.Header("Cache-Control", "no-store")
		task, err := jobs.Latest(c.Request.Context(), c.Query("protocol"), c.Query("channelId"), c.Query("mode"))
		if err != nil {
			quickTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"task": task})
	})
	group.POST("/quick-tests/:id/stop", func(c *gin.Context) {
		if jobs == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "后台测试尚未初始化"})
			return
		}
		task, err := jobs.Cancel(c.Request.Context(), c.Query("protocol"), c.Query("channelId"), c.Query("mode"), c.Param("id"))
		if err != nil {
			quickTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, task)
	})
}

func quickTestError(c *gin.Context, err error) {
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
	c.JSON(status, gin.H{"error": err.Error()})
}
