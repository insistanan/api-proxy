package agentflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	domain "insistanan/api-proxy/internal/management/agentflow"
)

const sseHeartbeatInterval = 20 * time.Second

// AgentCatalogFunc 提供本机五类客户端的安装状态、模型清单与思考等级快照。
type AgentCatalogFunc func(ctx context.Context, force bool) []domain.InstalledAgent

type flowSavePayload struct {
	domain.FlowInput
	UpdatedAt int64  `json:"updatedAt"`
	RequestID string `json:"requestId"`
}

// RegisterAdmin 注册管理台使用的智能体编排接口（挂载于 /api 组，走管理鉴权）。
func RegisterAdmin(group common.Router, store *domain.Store, catalog AgentCatalogFunc, cfg *config.ConfigManager) {
	routes := group.With(common.NoStoreMiddleware, common.RequireService(store != nil, "智能体编排不可用，请查看网关运行日志"))
	routes.Get("/agent-flows/relay-policy", common.Handle(func(c *common.Context) {
		c.JSON(http.StatusOK, cfg.GetOfficialSkillsSettings().AgentFlow)
	}))
	routes.Put("/agent-flows/relay-policy", saveRelayPolicy(cfg))
	routes.Get("/agent-flows/agents", common.Handle(func(c *common.Context) {
		if catalog == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "智能体目录不可用"})
			return
		}
		force := c.Query("force") == "1" || c.Query("force") == "true"
		c.JSON(http.StatusOK, catalog(c.Request.Context(), force))
	}))

	routes.Get("/agent-flows/flows", common.JSONQuery(store.ListFlows, respondError))
	routes.Post("/agent-flows/flows", common.JSONBody(http.StatusCreated, bindJSON("编排画布格式无效"), func(c *common.Context, payload flowSavePayload) (domain.Flow, error) {
		return store.CreateFlow(c.Request.Context(), payload.RequestID, payload.FlowInput)
	}, respondError))
	routes.Put("/agent-flows/flows/{id}", common.JSONBody(http.StatusOK, bindJSON("编排画布格式无效"), func(c *common.Context, payload flowSavePayload) (domain.Flow, error) {
		return store.SaveFlow(c.Request.Context(), c.Param("id"), payload.UpdatedAt, payload.FlowInput)
	}, respondError))
	routes.Delete("/agent-flows/flows/{id}", common.Handle(func(c *common.Context) {
		revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "缺少有效的编排修订号"})
			return
		}
		common.WriteJSON(c, http.StatusNoContent, nil, store.DeleteFlow(c.Request.Context(), c.Param("id"), revision), respondError)
	}))

	routes.Post("/agent-flows/runs", common.JSONBody(http.StatusCreated, bindJSON("启动参数无效"), func(c *common.Context, input domain.LaunchInput) (domain.RunDetail, error) {
		ctx := c.Request.Context()
		if catalog == nil {
			return domain.RunDetail{}, fmt.Errorf("%w: 智能体目录不可用", domain.ErrInvalid)
		}
		return store.Launch(ctx, input, catalog(ctx, true))
	}, respondError))
	routes.Post("/agent-flows/runs/{id}/control", common.JSONBody(http.StatusOK, bindJSON("控制参数无效"), func(c *common.Context, input domain.Control) (domain.ControlReceipt, error) {
		return store.Control(c.Request.Context(), c.Param("id"), input)
	}, respondError))
	routes.Post("/agent-flows/runs/{id}/tasks", common.JSONBody(http.StatusOK, bindJSON("追加任务参数无效"), func(c *common.Context, input domain.AppendInput) (domain.ControlReceipt, error) {
		if catalog == nil {
			return domain.ControlReceipt{}, fmt.Errorf("%w: 智能体目录不可用", domain.ErrInvalid)
		}
		return store.Append(c.Request.Context(), c.Param("id"), input, catalog(c.Request.Context(), true))
	}, respondError))
	registerImages(routes, store)
	routes.Get("/agent-flows/stream", streamCatalog(store))
	routes.Get("/agent-flows/runs", common.Handle(func(c *common.Context) {
		limit := 0
		if raw := c.Query("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, map[string]any{"error": "limit 必须是整数"})
				return
			}
			limit = parsed
		}
		runs, err := store.ListRuns(c.Request.Context(), limit)
		common.WriteJSON(c, http.StatusOK, runs, err, respondError)
	}))
	routes.Get("/agent-flows/runs/{id}", common.Handle(func(c *common.Context) {
		detail, err := store.GetRun(c.Request.Context(), c.Param("id"))
		common.WriteJSON(c, http.StatusOK, detail, err, respondError)
	}))
	routes.Get("/agent-flows/runs/{id}/stream", streamRun(store))
	routes.Delete("/agent-flows/runs/{id}", common.Handle(func(c *common.Context) {
		force := c.Query("force") == "1" || strings.EqualFold(c.Query("force"), "true")
		var err error
		if force {
			err = store.DeleteRunForce(c.Request.Context(), c.Param("id"))
		} else {
			err = store.DeleteRun(c.Request.Context(), c.Param("id"))
		}
		common.WriteJSON(c, http.StatusNoContent, nil, err, respondError)
	}))
}

func saveRelayPolicy(cfg *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var edit struct {
			Previous *config.AgentFlowSkillSettings `json:"previous"`
			Field    string                         `json:"field"`
			Enabled  *bool                          `json:"enabled"`
		}
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
		if err != nil || domain.DecodeRequest(raw, &edit) != nil || edit.Previous == nil || edit.Enabled == nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "接力设置格式无效"})
			return
		}
		previous := cfg.GetOfficialSkillsSettings()
		if *edit.Previous != previous.AgentFlow {
			common.WriteSaveError(c, "接力设置已变化，请重新读取", config.ErrConfigConflict)
			return
		}
		next := previous
		switch edit.Field {
		case "naturalRelay":
			next.AgentFlow.NaturalRelay = *edit.Enabled
		case "autoResume":
			next.AgentFlow.AutoResume = *edit.Enabled
		case "shareHistory":
			next.AgentFlow.ShareHistory = *edit.Enabled
		case "shareImages":
			next.AgentFlow.ShareImages = *edit.Enabled
		default:
			c.JSON(http.StatusBadRequest, map[string]any{"error": "未知的接力设置"})
			return
		}
		if _, err := cfg.UpdateOfficialSkillsSettings(previous, next); err != nil {
			common.WriteSaveError(c, "无法保存接力设置", err)
			return
		}
		c.JSON(http.StatusOK, next.AgentFlow)
	})
}

func bindJSON(invalid string) func(*common.Context, any) bool {
	return func(c *common.Context, target any) bool {
		switch target.(type) {
		case *domain.LaunchInput, *domain.Control, *domain.AppendInput:
			raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, domain.MaxBundleBytes))
			if err != nil || domain.DecodeRequest(raw, target) != nil {
				c.JSON(http.StatusBadRequest, map[string]any{"error": invalid})
				return false
			}
			return true
		default:
			return common.BindJSONOrError(c, target, invalid)
		}
	}
}

func respondError(c *common.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalid):
		c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
	case errors.Is(err, domain.ErrNotFound):
		c.JSON(http.StatusNotFound, map[string]any{"error": err.Error()})
	case errors.Is(err, domain.ErrConflict):
		c.JSON(http.StatusConflict, map[string]any{"error": err.Error()})
	default:
		log.Printf("[AgentFlow-API] 请求处理失败: %v", err)
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "智能体编排请求失败，请查看网关运行日志"})
	}
}

func streamCatalog(store *domain.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		// 先订阅再读取列表，避免快照与实时增量之间漏掉新建事件。
		ch, unsubscribe := store.SubscribeCatalog()
		defer unsubscribe()

		runs, err := store.ListRuns(c.Request.Context(), 100)
		if err != nil {
			respondError(c, err)
			return
		}
		flusher, ok := prepareSSE(c)
		if !ok {
			return
		}
		if err := writeSSEJSON(c.Writer, flusher, map[string]any{"kind": "catalog_snapshot", "runs": runs}); err != nil {
			return
		}
		pumpSSE(c, flusher, ch)
	})
}

func streamRun(store *domain.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		runID := c.Param("id")
		// 先订阅再读取快照，避免历史事件与实时推送之间出现空窗。
		ch, unsubscribe := store.SubscribeRun(runID)
		defer unsubscribe()

		detail, err := store.GetRun(c.Request.Context(), runID)
		if err != nil {
			respondError(c, err)
			return
		}
		flusher, ok := prepareSSE(c)
		if !ok {
			return
		}
		if err := writeSSEJSON(c.Writer, flusher, map[string]any{"kind": "snapshot", "run": detail.Run, "events": detail.Events}); err != nil {
			return
		}
		pumpSSE(c, flusher, ch)
	})
}

func prepareSSE(c *common.Context) (http.Flusher, bool) {
	_, ok := c.Writer.Unwrap().(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "当前连接不支持流式推送"})
		return nil, false
	}
	common.SetSSEHeaders(c)
	c.Status(http.StatusOK)
	return c.Writer, true
}

func pumpSSE[T domain.CatalogMessage | domain.RunMessage](c *common.Context, flusher http.Flusher, ch <-chan T) {
	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := common.WriteStreamString(c.Writer, flusher, ": ping\n\n"); err != nil {
				return
			}
		case msg, open := <-ch:
			if !open {
				return
			}
			if err := writeSSEJSON(c.Writer, flusher, msg); err != nil {
				return
			}
		}
	}
}

func writeSSEJSON(w http.ResponseWriter, flusher http.Flusher, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return common.WriteStreamString(w, flusher, "data: "+string(raw)+"\n\n")
}
