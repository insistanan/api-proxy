package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"io"
	"net/http"
)

func RegisterTransfer(group *gin.RouterGroup, s *clients.SkillsAPI, m *mcpsync.Service) {
	routes := group.Group("/extensions", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	routes.GET("/inventory", common.JSONHandler(200, func(_ *gin.Context) (clients.Selection, error) {
		return s.ExtensionInventory(m)
	}, respondClientInternalError))
	routes.POST("/export", func(c *gin.Context) {
		var sel clients.Selection
		if !common.BindJSON(c, &sel, "无效的导出范围") {
			return
		}
		data, err := s.ExportExtensions(m, sel)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		mime := "application/zip"
		if len(sel.Skills) == 0 {
			mime = "application/json"
		}
		c.Data(200, mime, data)
	})
	routes.POST("/import", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, clients.ExtensionLimit+(1<<20))
		data, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.JSON(400, gin.H{"error": "无法读取备份或文件过大"})
			return
		}
		preview, err := s.ImportExtensions(m, data, c.Query("revision"), c.QueryArray("apply"))
		common.WriteJSON(c, 200, preview, err, clientBadRequest)
	})
}
