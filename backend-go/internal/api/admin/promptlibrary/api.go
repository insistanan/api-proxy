package promptlibrary

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	domain "insistanan/api-proxy/internal/management/promptlibrary"
)

type API struct{ store *domain.Store }

func Register(group *gin.RouterGroup, store *domain.Store) {
	a := &API{store: store}
	routes := group.Group("/prompt-library")
	routes.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if a.store == nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "提示词库不可用"})
			return
		}
		c.Next()
	})
	routes.GET("", a.list)
	routes.POST("", a.create)
	routes.PUT("/:id", a.update)
	routes.DELETE("/:id", a.delete)
	routes.POST("/import", a.importEntries)
}

func bind(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024*1024)
	if err := c.ShouldBindJSON(target); err != nil {
		c.JSON(400, gin.H{"error": "提示词请求格式无效或超过 16 MiB"})
		return false
	}
	return true
}

func respondError(c *gin.Context, err error) {
	var status int
	switch {
	case errors.Is(err, domain.ErrInvalid):
		status = 400
	case errors.Is(err, domain.ErrNotFound):
		status = 404
	case errors.Is(err, domain.ErrConflict):
		status = 409
	default:
		log.Printf("[PromptLibrary-API] 提示词库操作失败: %v", err)
		c.JSON(500, gin.H{"error": "提示词库操作失败，请查看网关运行日志"})
		return
	}
	c.JSON(status, gin.H{"error": err.Error()})
}

func (a *API) list(c *gin.Context) {
	entries, err := a.store.List(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(200, entries)
}

func (a *API) create(c *gin.Context) {
	var req domain.Input
	if !bind(c, &req) {
		return
	}
	entry, err := a.store.Create(c.Request.Context(), req)
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(201, entry)
}

func (a *API) update(c *gin.Context) {
	var req struct {
		domain.Input
		UpdatedAt int64 `json:"updatedAt"`
	}
	if !bind(c, &req) {
		return
	}
	entry, err := a.store.Update(c.Request.Context(), c.Param("id"), req.UpdatedAt, req.Input)
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(200, entry)
}

func (a *API) delete(c *gin.Context) {
	revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
	if err != nil || revision <= 0 {
		c.JSON(400, gin.H{"error": "删除提示词须提供有效的 updatedAt 查询参数"})
		return
	}
	if err := a.store.Delete(c.Request.Context(), c.Param("id"), revision); err != nil {
		respondError(c, err)
		return
	}
	c.Status(204)
}

func (a *API) importEntries(c *gin.Context) {
	var req struct {
		Prompts []domain.Input `json:"prompts"`
	}
	if !bind(c, &req) {
		return
	}
	result, err := a.store.Import(c.Request.Context(), req.Prompts)
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(200, result)
}
