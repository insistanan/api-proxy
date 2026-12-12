package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"io"
	"net/http"
)

func RegisterTransfer(group *gin.RouterGroup, s *clients.SkillsAPI, m *mcpsync.Service) {
	routes := group.Group("/extensions", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	routes.GET("/inventory", func(c *gin.Context) {
		names, err := s.ExtensionInventory(m)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, names)
	})
	routes.POST("/export", func(c *gin.Context) {
		var sel clients.Selection
		if err := c.ShouldBindJSON(&sel); err != nil {
			c.JSON(400, gin.H{"error": "无效的导出范围"})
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
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, preview)
	})
}
