package agentflow

import (
	"io"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/agentflow"
)

func registerImages(routes common.Router, store *domain.Store) {
	routes.Post("/agent-flows/images", common.Handle(func(c *common.Context) {
		data, ok := readUpload(c, domain.MaxImageBytes)
		if !ok {
			return
		}
		id, err := store.PutImage(data)
		common.WriteJSON(c, http.StatusCreated, map[string]any{"id": id}, err, respondError)
	}))
	routes.Get("/agent-flows/images/{id}", common.Handle(func(c *common.Context) {
		data, err := store.Image(c.Param("id"))
		if err != nil {
			respondError(c, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, http.DetectContentType(data), data)
	}))
	routes.Post("/agent-flows/templates/export", common.Handle(func(c *common.Context) {
		var graph domain.FlowInput
		if !common.BindJSONOrError(c, &graph, "模板格式无效") {
			return
		}
		data, err := store.ExportTemplate(graph, c.Query("format"))
		if err != nil {
			respondError(c, err)
			return
		}
		c.Data(http.StatusOK, "application/octet-stream", data)
	}))
	routes.Post("/agent-flows/templates/import", common.Handle(func(c *common.Context) {
		data, ok := readUpload(c, domain.MaxBundleBytes)
		if !ok {
			return
		}
		graph, err := store.ImportTemplate(data, c.Query("confirm") == "1")
		common.WriteJSON(c, http.StatusOK, graph, err, respondError)
	}))
}

func readUpload(c *common.Context, limit int64) ([]byte, bool) {
	body := http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	data, err := io.ReadAll(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "文件过大或无法读取"})
		return nil, false
	}
	return data, true
}
