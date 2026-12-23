package usage

import (
	"log"
	"net/http"
	"strconv"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/storage/usageledger"
)

func Register(parent common.Router, store *usageledger.Store) {
	routes := parent.With(common.RequireService(store != nil, "用量账本不可用，请查看网关运行日志"))
	routes.Get("/usage-journal/status", common.Handle(func(c *common.Context) {
		c.JSON(http.StatusOK, store.Status(time.Now()))
	}))
	routes.Post("/usage-journal/enable", common.Handle(func(c *common.Context) {
		var input struct {
			TimeZone string `json:"timeZone"`
		}
		if err := common.BindJSON(c, &input); err != nil || input.TimeZone == "" || input.TimeZone == "Local" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "请提供有效的统计时区"})
			return
		}
		zone, err := time.LoadLocation(input.TimeZone)
		if err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无法识别统计时区"})
			return
		}
		if err := store.Enable(c.Request.Context(), zone, time.Now()); err != nil {
			reportError(c, "启用用量账本失败", err)
			return
		}
		c.JSON(http.StatusOK, store.Status(time.Now()))
	}))
	routes.Get("/usage-journal/calendar", common.Handle(func(c *common.Context) {
		year, err := strconv.Atoi(c.Query("year"))
		if err != nil || year < 1970 || year > 9998 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的统计年份"})
			return
		}
		data, err := store.Calendar(c.Request.Context(), year, time.Now())
		if err != nil {
			reportError(c, "读取用量日历失败", err)
			return
		}
		c.JSON(http.StatusOK, data)
	}))
	routes.Get("/usage-journal/days/{date}", common.Handle(func(c *common.Context) {
		date := c.Param("date")
		if parsed, err := time.Parse("2006-01-02", date); err != nil || parsed.Year() < 1970 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的统计日期"})
			return
		}
		data, err := store.Daily(c.Request.Context(), date, time.Now())
		if err != nil {
			reportError(c, "读取每日用量失败", err)
			return
		}
		c.JSON(http.StatusOK, data)
	}))
}

func reportError(c *common.Context, message string, err error) {
	log.Printf("[UsageJournal-API] %s: %v", message, err)
	c.JSON(http.StatusInternalServerError, map[string]any{"error": message})
}
