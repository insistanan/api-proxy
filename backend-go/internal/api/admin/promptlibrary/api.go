package promptlibrary

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/promptlibrary"
)

type promptEdit struct {
	domain.Input
	UpdatedAt int64 `json:"updatedAt"`
}

type chainEdit struct {
	domain.Chain
	Draft *domain.ChainDraftRef `json:"draft"`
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
	chains := routes.Group("/chains")
	chains.GET("", common.JSONQuery(store.ListChains, respondError))
	chains.POST("", common.JSONBody(201, bind, func(c *gin.Context, req chainEdit) (domain.Chain, error) {
		return store.SaveChain(c.Request.Context(), "", 0, req.ChainInput, req.Draft)
	}, respondError))
	chains.PUT("/:id", common.JSONBody(200, bind, func(c *gin.Context, req chainEdit) (domain.Chain, error) {
		return store.SaveChain(c.Request.Context(), c.Param("id"), req.UpdatedAt, req.ChainInput, req.Draft)
	}, respondError))
	chains.DELETE("/:id", common.JSONHandler(204, func(c *gin.Context) (any, error) {
		revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
		if err != nil || revision <= 0 {
			return nil, domain.ErrInvalid
		}
		var draft *domain.ChainDraftRef
		if id := c.Query("draftId"); id != "" {
			stamp, err := strconv.ParseInt(c.Query("draftUpdatedAt"), 10, 64)
			if err != nil || stamp <= 0 {
				return nil, domain.ErrInvalid
			}
			draft = &domain.ChainDraftRef{ID: id, UpdatedAt: stamp}
		}
		return nil, store.DeleteChain(c.Request.Context(), c.Param("id"), revision, draft)
	}, respondError))
	drafts := routes.Group("/chain-drafts")
	drafts.GET("", common.JSONQuery(store.ListChainDrafts, respondError))
	drafts.PUT("", common.JSONBody(200, bind, func(c *gin.Context, req domain.ChainDraft) (domain.ChainDraftRef, error) {
		return store.SaveChainDraft(c.Request.Context(), req)
	}, respondError))
	drafts.DELETE("/:id", deleteWithRevision(store.DeleteChainDraft))
	routes.POST("", common.JSONBody(201, bind, func(c *gin.Context, req domain.Input) (domain.Entry, error) {
		return store.Create(c.Request.Context(), req)
	}, respondError))
	routes.PUT("/:id", common.JSONBody(200, bind, func(c *gin.Context, req promptEdit) (domain.Entry, error) {
		return store.Update(c.Request.Context(), c.Param("id"), req.UpdatedAt, req.Input)
	}, respondError))
	routes.DELETE("/:id", deleteWithRevision(store.Delete))
	routes.POST("/import", common.JSONBody(200, bind, func(c *gin.Context, req promptImport) (domain.ImportResult, error) {
		return store.Import(c.Request.Context(), req.Prompts)
	}, respondError))
}

func deleteWithRevision(remove func(context.Context, string, int64) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
		if err != nil || revision <= 0 {
			c.JSON(400, gin.H{"error": "删除提示词须提供有效的 updatedAt 查询参数"})
			return
		}
		common.WriteJSON(c, 204, nil, remove(c.Request.Context(), c.Param("id"), revision), respondError)
	}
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
