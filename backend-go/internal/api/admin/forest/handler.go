package forest

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/forest"
)

func Register(parent *gin.RouterGroup, store *domain.Store) {
	r := parent.Group("/forest", func(c *gin.Context) {
		if store == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "个人森林不可用，请检查网关运行日志"})
			return
		}
		c.Next()
	})
	r.GET("/world", forestReadAt(store.World))
	r.POST("/visit", func(c *gin.Context) {
		common.WriteJSON(c, http.StatusNoContent, nil, store.Visit(c.Request.Context(), time.Now()), respondError)
	})
	r.POST("/trees/:id/recover", forestTreeEdit(store.RecoverTree))
	r.GET("/events", func(c *gin.Context) {
		after, ok := nonnegative(c, c.DefaultQuery("after", "0"))
		if !ok {
			return
		}
		value, err := store.Events(c.Request.Context(), after)
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	})
	r.GET("/events/:id", common.JSONHandler(http.StatusOK, func(c *gin.Context) (domain.Event, error) {
		return store.Event(c.Request.Context(), c.Param("id"))
	}, respondError))
	r.GET("/trees/:id", withID(func(c *gin.Context, id int64) {
		value, err := store.Tree(c.Request.Context(), id)
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	}))
	r.GET("/scene", func(c *gin.Context) {
		var since *int64
		if raw, exists := c.GetQuery("since"); exists {
			value, ok := nonnegative(c, raw)
			if !ok {
				return
			}
			since = &value
		}
		value, err := store.Scene(c.Request.Context(), since)
		if err == nil && value == nil {
			c.Status(http.StatusNoContent)
			return
		}
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	})
	r.PATCH("/trees/:id", forestTreeEdit(store.EditTree))
	r.GET("/days/:date", func(c *gin.Context) {
		after, ok := nonnegative(c, c.DefaultQuery("after", "0"))
		if !ok {
			return
		}
		value, err := store.Day(c.Request.Context(), c.Param("date"), after)
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	})
	r.POST("/timer", forestCommandAt(store.ChangeTimer))
	r.POST("/auto-break", forestCommandAt(store.ChangeAutoBreak))
	r.GET("/timer", forestReadAt(store.Timer))
	r.POST("/ornaments/:id", func(c *gin.Context) {
		common.WriteJSON(c, http.StatusNoContent, nil, store.Redeem(c.Request.Context(), c.Param("id"), time.Now()), respondError)
	})
}

func forestReadAt[T any](read func(context.Context, time.Time) (T, error)) gin.HandlerFunc {
	return common.JSONQuery(func(ctx context.Context) (T, error) { return read(ctx, time.Now()) }, respondError)
}

func forestCommandAt[I, T any](write func(context.Context, I, time.Time) (T, error)) gin.HandlerFunc {
	return common.JSONBody(http.StatusOK, bind, func(c *gin.Context, input I) (T, error) {
		return write(c.Request.Context(), input, time.Now())
	}, respondError)
}

func forestTreeEdit[I any](write func(context.Context, int64, I, time.Time) error) gin.HandlerFunc {
	return withID(func(c *gin.Context, id int64) {
		var input I
		if bind(c, &input) {
			common.WriteJSON(c, http.StatusNoContent, nil, write(c.Request.Context(), id, input, time.Now()), respondError)
		}
	})
}

func bind(c *gin.Context, input any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(input); err != nil {
		respondError(c, domain.ErrInvalid)
		return false
	}
	return true
}

func withID(handle func(*gin.Context, int64)) gin.HandlerFunc {
	return func(c *gin.Context) {
		if id, ok := nonnegative(c, c.Param("id")); ok {
			handle(c, id)
		}
	}
}

func nonnegative(c *gin.Context, raw string) (int64, bool) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		respondError(c, domain.ErrInvalid)
		return 0, false
	}
	return value, true
}

func respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, domain.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, domain.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": domain.ErrConflict.Error()})
	default:
		log.Printf("[Forest-API] 个人森林操作失败: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "个人森林操作失败，请查看网关运行日志"})
	}
}
