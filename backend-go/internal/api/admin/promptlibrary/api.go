package promptlibrary

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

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

func Register(group common.Router, store *domain.Store) {
	routes := group.With(common.NoStoreMiddleware, common.RequireService(store != nil, "提示词库不可用"))
	routes.Get("/prompt-library", common.JSONQuery(store.List, respondError))
	routes.Get("/prompt-library/chains", common.JSONQuery(store.ListChains, respondError))
	routes.Post("/prompt-library/chains", common.JSONBody(201, bind, func(c *common.Context, req chainEdit) (domain.Chain, error) {
		return store.SaveChain(c.Request.Context(), "", 0, req.ChainInput, req.Draft)
	}, respondError))
	routes.Put("/prompt-library/chains/{id}", common.JSONBody(200, bind, func(c *common.Context, req chainEdit) (domain.Chain, error) {
		return store.SaveChain(c.Request.Context(), c.Param("id"), req.UpdatedAt, req.ChainInput, req.Draft)
	}, respondError))
	routes.Delete("/prompt-library/chains/{id}", common.JSONHandler(204, func(c *common.Context) (any, error) {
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
	routes.Get("/prompt-library/chain-drafts", common.JSONQuery(store.ListChainDrafts, respondError))
	routes.Put("/prompt-library/chain-drafts", common.JSONBody(200, bind, func(c *common.Context, req domain.ChainDraft) (domain.ChainDraftRef, error) {
		return store.SaveChainDraft(c.Request.Context(), req)
	}, respondError))
	routes.Delete("/prompt-library/chain-drafts/{id}", deleteWithRevision(store.DeleteChainDraft))
	routes.Post("/prompt-library", common.JSONBody(201, bind, func(c *common.Context, req domain.Input) (domain.Entry, error) {
		return store.Create(c.Request.Context(), req)
	}, respondError))
	routes.Put("/prompt-library/{id}", common.JSONBody(200, bind, func(c *common.Context, req promptEdit) (domain.Entry, error) {
		return store.Update(c.Request.Context(), c.Param("id"), req.UpdatedAt, req.Input)
	}, respondError))
	routes.Delete("/prompt-library/{id}", deleteWithRevision(store.Delete))
	routes.Post("/prompt-library/import", common.JSONBody(200, bind, func(c *common.Context, req promptImport) (domain.ImportResult, error) {
		return store.Import(c.Request.Context(), req.Prompts)
	}, respondError))
}

func deleteWithRevision(remove func(context.Context, string, int64) error) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		revision, err := strconv.ParseInt(c.Query("updatedAt"), 10, 64)
		if err != nil || revision <= 0 {
			c.JSON(400, map[string]any{"error": "删除提示词须提供有效的 updatedAt 查询参数"})
			return
		}
		common.WriteJSON(c, 204, nil, remove(c.Request.Context(), c.Param("id"), revision), respondError)
	})
}

func bind(c *common.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024*1024)
	return common.BindJSONOrError(c, target, "提示词请求格式无效或超过 16 MiB")
}

func respondError(c *common.Context, err error) {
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
		c.JSON(500, map[string]any{"error": "提示词库操作失败，请查看网关运行日志"})
		return
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}
