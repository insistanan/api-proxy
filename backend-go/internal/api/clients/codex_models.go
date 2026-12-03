package clients

import (
	"errors"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func SaveCodexModelCatalog() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SaveCodexModelCatalogRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Codex 模型目录请求无效"})
			return
		}
		result, err := clients.SaveCodexModelCatalog(c.Request.Context(), req)
		if err != nil {
			respondCodexModelError(c, err)
			return
		}
		c.JSON(200, result)
	}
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
