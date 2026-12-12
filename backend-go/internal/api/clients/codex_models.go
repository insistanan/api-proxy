package clients

import (
	"errors"
	"insistanan/api-proxy/internal/api/common"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func SaveCodexModelCatalog() gin.HandlerFunc {
	return common.JSONBody(200, func(c *gin.Context, req any) bool {
		return common.BindJSON(c, req, "Codex 模型目录请求无效")
	}, func(c *gin.Context, req clients.SaveCodexModelCatalogRequest) (clients.CodexModelCatalogResponse, error) {
		return clients.SaveCodexModelCatalog(c.Request.Context(), req)
	}, respondCodexModelError)
}

func respondCodexModelError(c *gin.Context, err error) {
	var fileErr *clients.ClientFileError
	var revisionErr *clients.ClientRevisionError
	if errors.As(err, &fileErr) || errors.As(err, &revisionErr) || filetxn.Committed(err) || errors.Is(err, filetxn.ErrConflict) {
		respondClientFileError(c, err)
		return
	}
	var inputErr clients.CodexUserInputError
	if errors.As(err, &inputErr) {
		c.JSON(400, gin.H{"error": inputErr.Error()})
		return
	}
	c.JSON(500, gin.H{"error": err.Error()})
}
