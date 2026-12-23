package clients

import (
	"io"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/mcpsync"
)

func RegisterTransfer(group common.Router, s *clients.SkillsAPI, m *mcpsync.Service) {
	routes := group.With(common.NoStoreMiddleware)
	routes.Get("/extensions/inventory", common.JSONHandler(200, func(_ *common.Context) (clients.Selection, error) {
		return s.ExtensionInventory(m)
	}, respondClientInternalError))
	routes.Post("/extensions/export", common.Handle(func(c *common.Context) {
		var sel clients.Selection
		if !common.BindJSONOrError(c, &sel, "无效的导出范围") {
			return
		}
		data, err := s.ExportExtensions(m, sel)
		if err != nil {
			c.JSON(400, map[string]any{"error": err.Error()})
			return
		}
		mime := "application/zip"
		if len(sel.Skills) == 0 {
			mime = "application/json"
		}
		c.Data(200, mime, data)
	}))
	routes.Post("/extensions/import", common.Handle(func(c *common.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, clients.ExtensionLimit+(1<<20))
		data, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.JSON(400, map[string]any{"error": "无法读取备份或文件过大"})
			return
		}
		preview, err := s.ImportExtensions(m, data, c.Query("revision"), c.Request.URL.Query()["apply"])
		common.WriteJSON(c, 200, preview, err, clientBadRequest)
	}))
}
