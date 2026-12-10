package promptlibrary

import (
	"errors"
	"insistanan/api-proxy/internal/api/common"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	domain "insistanan/api-proxy/internal/management/promptlibrary"
)

type promptEdit struct {
	domain.Input
	UpdatedAt int64 `json:"updatedAt"`
}

type promptImport struct {
	Prompts []domain.Input `json:"prompts"`
}

func Register(group *gin.RouterGroup, store *domain.Store) {
	routes := group.Group("/prompt-library", common.NoStore, func(c *gin.Context) {
		if store == nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "提示词库不可用"})
			return
		}
		c.Next()
	})
	routes.GET("", common.JSONQuery(store.List, respondError))
	routes.POST("", common.JSONBody(201, bind, func(c *gin.Context, req domain.Input) (domain.Entry, error) {
		return store.Create(c.Request.Context(), req)
	}, respondError))
	routes.PUT("/:id", common.JSONBody(200, bind, func(c *gin.Context, req promptEdit) (domain.Entry, error) {
		return store.Update(c.Request.Context(), c.Param("id"), req.UpdatedAt, req.Input)
	}, respondError))
	routes.DELETE("/:id", func(c *gin.Context) {
		revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
		if err != nil || revision <= 0 {
			c.JSON(400, gin.H{"error": "删除提示词须提供有效的 updatedAt 查询参数"})
			return
		}
		common.WriteJSON(c, 204, nil, store.Delete(c.Request.Context(), c.Param("id"), revision), respondError)
	})
	routes.POST("/import", common.JSONBody(200, bind, func(c *gin.Context, req promptImport) (domain.ImportResult, error) {
		return store.Import(c.Request.Context(), req.Prompts)
	}, respondError))
}

func bind(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024*1024)
	return common.BindJSON(c, target, "提示词请求格式无效或超过 16 MiB")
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
