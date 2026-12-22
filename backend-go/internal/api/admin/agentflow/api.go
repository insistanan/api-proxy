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

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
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
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "智能体目录不可用"})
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
	routes.POST("/runs/:id/control", common.JSONBody(http.StatusOK, bindJSON("控制参数无效"), func(c *gin.Context, input domain.Control) (domain.ControlReceipt, error) {
		return store.Control(c.Request.Context(), c.Param("id"), input)
	}, respondError))
	routes.POST("/runs/:id/tasks", common.JSONBody(http.StatusOK, bindJSON("追加任务参数无效"), func(c *gin.Context, input domain.AppendInput) (domain.ControlReceipt, error) {
		if catalog == nil {
			return domain.ControlReceipt{}, fmt.Errorf("%w: 智能体目录不可用", domain.ErrInvalid)
		}
		return store.Append(c.Request.Context(), c.Param("id"), input, catalog(c.Request.Context(), true))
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
		force := c.Query("force") == "1" || strings.EqualFold(c.Query("force"), "true")
		var err error
		if force {
			err = store.DeleteRunForce(c.Request.Context(), c.Param("id"))
		} else {
			err = store.DeleteRun(c.Request.Context(), c.Param("id"))
		}
		common.WriteJSON(c, http.StatusNoContent, nil, err, respondError)
	})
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
		switch target.(type) {
		case *domain.LaunchInput, *domain.Control, *domain.AppendInput:
			raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, domain.MaxBundleBytes))
			if err != nil || domain.DecodeRequest(raw, target) != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": invalid})
				return false
			}
			return true
		default:
			return common.BindJSON(c, target, invalid)
		}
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
		if err := writeSSEJSON(c.Writer, flusher, gin.H{"kind": "snapshot", "run": detail.Run, "events": detail.Events}); err != nil {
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

func pumpSSE[T domain.CatalogMessage | domain.RunMessage](c *gin.Context, flusher http.Flusher, ch <-chan T) {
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
