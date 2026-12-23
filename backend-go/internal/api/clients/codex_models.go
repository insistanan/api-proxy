package clients

import (
	"errors"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func SaveCodexModelCatalog() http.HandlerFunc {
	return common.JSONBody(200, func(c *common.Context, req any) bool {
		return common.BindJSONOrError(c, req, "Codex 模型目录请求无效")
	}, func(c *common.Context, req clients.SaveCodexModelCatalogRequest) (clients.CodexModelCatalogResponse, error) {
		return clients.SaveCodexModelCatalog(c.Request.Context(), req)
	}, respondCodexModelError)
}

func respondCodexModelError(c *common.Context, err error) {
	var fileErr *clients.ClientFileError
	var revisionErr *clients.ClientRevisionError
	if errors.As(err, &fileErr) || errors.As(err, &revisionErr) || filetxn.Committed(err) || errors.Is(err, filetxn.ErrConflict) {
		respondClientFileError(c, err)
		return
	}
	var inputErr clients.CodexUserInputError
	if errors.As(err, &inputErr) {
		c.JSON(400, map[string]any{"error": inputErr.Error()})
		return
	}
	c.JSON(500, map[string]any{"error": err.Error()})
}
