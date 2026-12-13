package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/search"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/storage/metrics"
)

type settingsForm struct {
	config.SearchSettings
	Revision string `json:"revision"`
}

func bind(c *gin.Context, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("无效的 JSON 请求：%w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("仅接受单个 JSON 对象")
	}
	return nil
}

func RegisterAdmin(group *gin.RouterGroup, cm *config.ConfigManager, logs *metrics.RequestLogStore) {
	g := group.Group("/search", func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
	g.GET("/config", func(c *gin.Context) {
		s := cm.GetSearchSettings()
		c.JSON(200, settingsForm{s, s.Revision()})
	})
	g.PUT("/config", func(c *gin.Context) {
		var f settingsForm
		if err := bind(c, &f); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		for i := range f.Channels {
			if f.Channels[i].Tags == nil {
				f.Channels[i].Tags = []string{}
			}
		}
		if err := cm.UpdateSearchSettings(f.SearchSettings, f.Revision); err != nil {
			status := 500
			if errors.Is(err, config.ErrSearchConflict) {
				status = 409
			} else if config.IsConfigError(err) {
				status = 400
			}
			c.JSON(status, gin.H{"error": err.Error(), "committed": config.IsCommittedError(err)})
			return
		}
		f.Revision = f.SearchSettings.Revision()
		c.JSON(200, f)
	})
	g.GET("/activity", activity(cm, logs))
	g.POST("/preview", preview)
	g.POST("/test", test(cm, logs))
}

func activity(cm *config.ConfigManager, logs *metrics.RequestLogStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		stats, err := logs.SearchChannelActivity(c.Request.Context(), time.Now())
		if err != nil {
			c.JSON(500, gin.H{"error": "读取搜索渠道活跃度失败"})
			return
		}
		settings := cm.GetSearchSettings()
		channels := make(map[string]gin.H, len(settings.Channels))
		for _, ch := range settings.Channels {
			admission := cm.SearchAdmission(ch)
			item := gin.H{
				"channelId":     ch.ID,
				"running":       admission.Running,
				"limit":         admission.Limit,
				"queued":        admission.Queued,
				"cooldownUntil": admission.CooldownUntil,
			}
			if record, ok := stats[ch.ID]; ok {
				item["segments"] = record.Segments
				item["rpm"] = record.RPM
				item["timeWindows"] = record.TimeWindows
				item["avgDurationMs"] = record.AvgDurationMs
				item["lastUsedAt"] = record.LastUsedAt
			}
			channels[ch.ID] = item
		}
		c.JSON(200, gin.H{"channels": channels})
	}
}

// test 对已保存的指定渠道发起一次真实调用，与代理入口共用选渠、准入和日志。
func test(cm *config.ConfigManager, logs *metrics.RequestLogStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var q search.Query
		if err := bind(c, &q); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		if q.ChannelID == "" || q.Operation != "search" && q.Operation != "read" {
			c.JSON(400, gin.H{"error": "请指定渠道和测试操作"})
			return
		}
		id := uuid.NewString()
		start := time.Now()
		out, failure := proxycore.SearchWeb(c.Request.Context(), cm, logs, cm.GetSearchSettings(), q, id)
		if failure != nil {
			c.JSON(failure.Status, gin.H{"requestId": id, "code": failure.Code, "error": failure.Message})
			return
		}
		out["durationMs"] = time.Since(start).Milliseconds()
		c.JSON(200, out)
	}
}

func preview(c *gin.Context) {
	var f struct {
		Template  string `json:"template"`
		Operation string `json:"operation"`
		Sample    any    `json:"sample"`
	}
	if err := bind(c, &f); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	op, err := conversion.ParseSearchTemplate(f.Template, f.Operation)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	result, err := search.Convert("custom", search.Query{Operation: f.Operation, Limit: 20, MaxChars: 50000}, op.Response, f.Sample)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, result)
}
