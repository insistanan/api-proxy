package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"

	"insistanan/api-proxy/internal/api/common"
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

func bind(c *common.Context, v any) error {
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

func RegisterAdmin(group common.Router, cm *config.ConfigManager, logs *metrics.RequestLogStore) {
	g := group.With(common.NoStoreMiddleware)
	respondConfig := func(c *common.Context) {
		s := cm.GetSearchSettings()
		c.JSON(200, settingsForm{s, s.Revision()})
	}
	g.Get("/search/config", common.Handle(respondConfig))
	g.Put("/search/config", common.Handle(func(c *common.Context) {
		var f settingsForm
		if err := bind(c, &f); err != nil {
			c.JSON(400, map[string]any{"error": err.Error()})
			return
		}
		if err := cm.UpdateSearchSettings(f.SearchSettings, f.Revision); err != nil {
			status := http.StatusInternalServerError
			committed := config.IsCommittedError(err)
			if !committed && errors.Is(err, config.ErrConfigConflict) {
				status = http.StatusConflict
			} else if !committed && config.IsConfigError(err) {
				status = http.StatusBadRequest
			}
			c.JSON(status, map[string]any{"error": err.Error(), "committed": committed})
			return
		}
		respondConfig(c)
	}))
	g.Get("/search/activity", activity(cm, logs))
	g.Post("/search/preview", common.Handle(preview))
	g.Post("/search/test", test(cm, logs))
}

func activity(cm *config.ConfigManager, logs *metrics.RequestLogStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		stats, err := logs.SearchChannelActivity(c.Request.Context(), time.Now())
		if err != nil {
			c.JSON(500, map[string]any{"error": "读取搜索渠道活跃度失败"})
			return
		}
		settings := cm.GetSearchSettings()
		channels := make(map[string]map[string]any, len(settings.Channels))
		for _, ch := range settings.Channels {
			admission := cm.SearchAdmission(ch)
			item := map[string]any{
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
		c.JSON(200, map[string]any{"channels": channels})
	})
}

// test 对已保存的指定渠道发起一次真实调用，与代理入口共用选渠、准入和日志。
func test(cm *config.ConfigManager, logs *metrics.RequestLogStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var q search.Query
		if err := bind(c, &q); err != nil {
			c.JSON(400, map[string]any{"error": err.Error()})
			return
		}
		if q.ChannelID == "" || q.Operation != "search" && q.Operation != "read" {
			c.JSON(400, map[string]any{"error": "请指定渠道和测试操作"})
			return
		}
		id := uuid.NewString()
		start := time.Now()
		out, failure := proxycore.SearchWeb(c.Request.Context(), cm, logs, cm.GetSearchSettings(), q, id)
		if failure != nil {
			c.JSON(failure.Status, map[string]any{"requestId": id, "code": failure.Code, "error": failure.Message})
			return
		}
		out["durationMs"] = time.Since(start).Milliseconds()
		c.JSON(200, out)
	})
}

func preview(c *common.Context) {
	var f struct {
		Template  string `json:"template"`
		Operation string `json:"operation"`
		Sample    any    `json:"sample"`
	}
	if err := bind(c, &f); err != nil {
		c.JSON(400, map[string]any{"error": err.Error()})
		return
	}
	op, err := conversion.ParseSearchTemplate(f.Template, f.Operation)
	if err != nil {
		c.JSON(400, map[string]any{"error": err.Error()})
		return
	}
	result, err := search.Convert("custom", search.Query{Operation: f.Operation, Limit: 20, MaxChars: 50000}, op.Response, f.Sample)
	if err != nil {
		c.JSON(400, map[string]any{"error": err.Error()})
		return
	}
	c.JSON(200, result)
}
