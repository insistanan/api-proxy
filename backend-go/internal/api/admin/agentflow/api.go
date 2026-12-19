package agentflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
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
func RegisterAdmin(group *gin.RouterGroup, store *domain.Store, catalog AgentCatalogFunc) {
	routes := group.Group("/agent-flows", common.NoStore, ensureAvailable(store))
	routes.GET("/agents", func(c *gin.Context) {
		if catalog == nil {
			c.JSON(http.StatusOK, []domain.InstalledAgent{})
			return
		}
		force := c.Query("force") == "1" || c.Query("force") == "true"
		c.JSON(http.StatusOK, catalog(c.Request.Context(), force))
	})

	routes.GET("/flows", common.JSONQuery(store.ListFlows, respondError))
	routes.POST("/flows", common.JSONBody(http.StatusCreated, bindJSON("编排画布格式无效"), func(c *gin.Context, payload flowSavePayload) (domain.Flow, error) {
		return store.CreateFlow(c.Request.Context(), payload.RequestID, payload.FlowInput)
	}, respondError))
	routes.PUT("/flows/:id", common.JSONBody(http.StatusOK, bindJSON("编排画布格式无效"), func(c *gin.Context, payload flowSavePayload) (domain.Flow, error) {
		return store.SaveFlow(c.Request.Context(), c.Param("id"), payload.UpdatedAt, payload.FlowInput)
	}, respondError))
	routes.DELETE("/flows/:id", func(c *gin.Context) {
		revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "缺少有效的编排修订号"})
			return
		}
		common.WriteJSON(c, http.StatusNoContent, nil, store.DeleteFlow(c.Request.Context(), c.Param("id"), revision), respondError)
	})

	routes.POST("/runs", common.JSONBody(http.StatusCreated, bindJSON("启动参数无效"), func(c *gin.Context, input domain.LaunchInput) (domain.RunDetail, error) {
		ctx := c.Request.Context()
		if catalog == nil {
			return domain.RunDetail{}, fmt.Errorf("%w: 智能体目录不可用", domain.ErrInvalid)
		}
		return store.Launch(ctx, input, catalog(ctx, true))
	}, respondError))
	routes.POST("/runs/:id/control", common.JSONBody(http.StatusOK, bindJSON("控制参数无效"), func(c *gin.Context, input domain.Control) (domain.Run, error) {
		return store.Control(c.Request.Context(), c.Param("id"), input)
	}, respondError))
	registerImages(routes, store)
	routes.GET("/stream", streamCatalog(store))
	routes.GET("/runs", func(c *gin.Context) {
		limit := 0
		if raw := c.Query("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "limit 必须是整数"})
				return
			}
			limit = parsed
		}
		runs, err := store.ListRuns(c.Request.Context(), limit)
		common.WriteJSON(c, http.StatusOK, runs, err, respondError)
	})
	routes.GET("/runs/:id", func(c *gin.Context) {
		detail, err := store.GetRun(c.Request.Context(), c.Param("id"))
		common.WriteJSON(c, http.StatusOK, detail, err, respondError)
	})
	routes.GET("/runs/:id/stream", streamRun(store))
	routes.DELETE("/runs/:id", func(c *gin.Context) {
		common.WriteJSON(c, http.StatusNoContent, nil, store.DeleteRun(c.Request.Context(), c.Param("id")), respondError)
	})
}

// RegisterProxy 注册供内置 Skill 与受控客户端调用的上报接口（走代理鉴权 PROXY_ACCESS_KEY）。
func RegisterProxy(r gin.IRoutes, env *config.EnvConfig, store *domain.Store) {
	guard := []gin.HandlerFunc{middleware.ProxyAuthMiddleware(env), common.NoStore, ensureAvailable(store)}
	r.POST("/v1/agent-flows/runs", append(guard, common.JSONBody(http.StatusCreated, bindJSON("运行请求格式无效"), func(c *gin.Context, input domain.CreateRunInput) (domain.RunDetail, error) {
		return store.CreateRun(c.Request.Context(), input)
	}, respondError))...)
	r.POST("/v1/agent-flows/runs/:id/events", append(guard, common.JSONBody(http.StatusCreated, bindJSON("事件格式无效"), func(c *gin.Context, input domain.AppendEventInput) (gin.H, error) {
		run, event, err := store.AppendEvent(c.Request.Context(), c.Param("id"), input)
		if err != nil {
			return nil, err
		}
		return gin.H{"run": run, "event": event}, nil
	}, respondError))...)
	r.GET("/v1/agent-flows/runs/:id", append(guard, func(c *gin.Context) {
		detail, err := store.GetRun(c.Request.Context(), c.Param("id"))
		if err == nil && detail.Run.Execution != nil {
			err = domain.ErrNotFound
		}
		common.WriteJSON(c, http.StatusOK, detail, err, respondError)
	})...)
}

func ensureAvailable(store *domain.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "智能体编排不可用，请查看网关运行日志"})
			return
		}
		c.Next()
	}
}

func bindJSON(invalid string) func(*gin.Context, any) bool {
	return func(c *gin.Context, target any) bool {
		return common.BindJSON(c, target, invalid)
	}
}

func respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, domain.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, domain.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		log.Printf("[AgentFlow-API] 请求处理失败: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "智能体编排请求失败，请查看网关运行日志"})
	}
}

func streamCatalog(store *domain.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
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
		if err := writeSSEJSON(c.Writer, flusher, gin.H{"kind": "catalog_snapshot", "runs": runs}); err != nil {
			return
		}
		pumpSSE(c, flusher, ch)
	}
}

func streamRun(store *domain.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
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
		runCopy := detail.Run
		if err := writeSSEJSON(c.Writer, flusher, domain.StreamMessage{
			Kind:   "snapshot",
			Run:    &runCopy,
			Events: detail.Events,
		}); err != nil {
			return
		}
		pumpSSE(c, flusher, ch)
	}
}

func prepareSSE(c *gin.Context) (http.Flusher, bool) {
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "当前连接不支持流式推送"})
		return nil, false
	}
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache, no-store")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	return flusher, true
}

func pumpSSE(c *gin.Context, flusher http.Flusher, ch <-chan domain.StreamMessage) {
	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(c.Writer, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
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
	if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
