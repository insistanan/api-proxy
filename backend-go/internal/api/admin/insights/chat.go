package insights

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/safety/llmgate"
)

func registerChat(group common.Router, manager *config.ConfigManager, store *insights.Store, service *insights.Service) {
	routes := group.With(common.NoStoreMiddleware)
	routes.Get("/insights/chat/route-options", common.Handle(func(c *common.Context) {
		options, err := (&llmgate.Caller{CfgManager: manager}).TextChannelOptions(c.Request.Context())
		common.WriteJSON(c, http.StatusOK, map[string]any{"options": options}, err, writeInsightsError)
	}))
	routes.Get("/insights/chat/messages", common.Handle(func(c *common.Context) {
		q := insights.MessageQuery{Limit: 50}
		for key, target := range map[string]*int64{"after": &q.After, "before": &q.Before} {
			if raw := c.Query(key); raw != "" {
				n, err := strconv.ParseInt(raw, 10, 64)
				if err != nil {
					c.JSON(http.StatusBadRequest, map[string]any{"error": key + " 无效"})
					return
				}
				*target = n
			}
		}
		if raw := c.Query("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, map[string]any{"error": "limit 无效"})
				return
			}
			q.Limit = n
		}
		messages, err := store.Messages(c.Request.Context(), q, time.Now())
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		// 客户端持有绘图占位时带 refresh=1，同时返回最近消息以替换同 ID 的占位；after 游标只返回新增内容。
		updates := []insights.ChatMessage{}
		if q.After > 0 && c.Query("refresh") == "1" {
			updates, err = store.Messages(c.Request.Context(), insights.MessageQuery{Limit: 30}, time.Now())
			if err != nil {
				writeInsightsError(c, err)
				return
			}
		}
		c.JSON(http.StatusOK, map[string]any{"messages": messages, "updates": updates})
	}))
	routes.Get("/insights/chat/members", common.Handle(func(c *common.Context) {
		members, err := store.Members(c.Request.Context())
		common.WriteJSON(c, http.StatusOK, map[string]any{"members": members}, err, writeInsightsError)
	}))
	routes.Put("/insights/chat/members/{key}", common.Handle(func(c *common.Context) {
		var edit insights.MemberEdit
		if !common.BindJSONOrError(c, &edit, "成员资料无效") {
			return
		}
		if edit.Routing != nil {
			if err := edit.Routing.Validate(manager); err != nil {
				writeInsightsError(c, err)
				return
			}
		}
		common.WriteJSON(c, http.StatusNoContent, nil, service.UpdateMember(c.Request.Context(), c.Param("key"), edit), writeInsightsError)
	}))
	routes.Post("/insights/chat/members/{key}/avatar", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, http.StatusAccepted, map[string]any{"status": "pending"}, service.QueueAvatar(c.Request.Context(), c.Param("key")), writeInsightsError)
	}))
	routes.Get("/insights/chat/media/{id}", common.Handle(func(c *common.Context) {
		image, err := store.Media(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		c.Header("Cache-Control", "private, max-age=86400, immutable")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, image.MIME, image.Data)
	}))
	routes.Post("/insights/chat/rounds", common.Handle(func(c *common.Context) {
		round, err := service.QueueRound(c.Request.Context())
		if err != nil {
			if errors.Is(err, insights.ErrConflict) {
				c.JSON(http.StatusConflict, map[string]any{"error": "大家正在聊"})
				return
			}
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, round)
	}))
	routes.Get("/insights/chat/jobs", common.Handle(func(c *common.Context) {
		jobs, err := store.Jobs(c.Request.Context())
		common.WriteJSON(c, http.StatusOK, map[string]any{"jobs": jobs}, err, writeInsightsError)
	}))
	routes.Post("/insights/chat/jobs/{id}/retry", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, http.StatusAccepted, map[string]any{"status": "pending"}, service.RetryJob(c.Request.Context(), c.Param("id")), writeInsightsError)
	}))
}
