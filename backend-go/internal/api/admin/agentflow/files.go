package agentflow

import (
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/agentflow"
)

func registerImages(routes *gin.RouterGroup, store *domain.Store) {
	routes.POST("/images", func(c *gin.Context) {
		data, ok := readUpload(c, domain.MaxImageBytes)
		if !ok {
			return
		}
		id, err := store.PutImage(data)
		common.WriteJSON(c, http.StatusCreated, gin.H{"id": id}, err, respondError)
	})
	routes.GET("/images/:id", func(c *gin.Context) {
		data, err := store.Image(c.Param("id"))
		if err != nil {
			respondError(c, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, http.DetectContentType(data), data)
	})
	routes.POST("/templates/export", func(c *gin.Context) {
		var graph domain.FlowInput
		if !common.BindJSON(c, &graph, "模板格式无效") {
			return
		}
		data, err := store.ExportTemplate(graph, c.Query("format"))
		if err != nil {
			respondError(c, err)
			return
		}
		c.Data(http.StatusOK, "application/octet-stream", data)
	})
	routes.POST("/templates/import", func(c *gin.Context) {
		data, ok := readUpload(c, domain.MaxBundleBytes)
		if !ok {
			return
		}
		graph, err := store.ImportTemplate(data, c.Query("confirm") == "1")
		common.WriteJSON(c, http.StatusOK, graph, err, respondError)
	})
}

func readUpload(c *gin.Context, limit int64) ([]byte, bool) {
	body := http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	data, err := io.ReadAll(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "文件过大或无法读取"})
		return nil, false
	}
	return data, true
}
