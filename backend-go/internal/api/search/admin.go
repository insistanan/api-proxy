package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/search"
)

type settingsForm struct {
	config.SearchSettings
	Revision string `json:"revision"`
}

func bind(c *gin.Context, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("无效的 JSON 请求：%w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("仅接受单个 JSON 对象")
	}
	return nil
}

func RegisterAdmin(group *gin.RouterGroup, cm *config.ConfigManager) {
	g := group.Group("/search", func(c *gin.Context) { c.Header("Cache-Control", "no-store"); c.Next() })
	g.GET("/config", func(c *gin.Context) {
		s := cm.GetSearchSettings()
		c.JSON(200, settingsForm{s, s.Revision()})
	})
	g.PUT("/config", func(c *gin.Context) {
		var f settingsForm
		if err := bind(c, &f); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		for i := range f.Channels {
			if f.Channels[i].Tags == nil {
				f.Channels[i].Tags = []string{}
			}
		}
		if err := cm.UpdateSearchSettings(f.SearchSettings, f.Revision); err != nil {
			status := 500
			if errors.Is(err, config.ErrSearchConflict) {
				status = 409
			} else if config.IsConfigError(err) {
				status = 400
			}
			c.JSON(status, gin.H{"error": err.Error(), "committed": config.IsCommittedError(err)})
			return
		}
		f.Revision = f.SearchSettings.Revision()
		c.JSON(200, f)
	})
	g.POST("/preview", preview)
}

func preview(c *gin.Context) {
	var f struct {
		Template  string `json:"template"`
		Operation string `json:"operation"`
		Sample    any    `json:"sample"`
	}
	if err := bind(c, &f); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	op, err := conversion.ParseSearchTemplate(f.Template, f.Operation)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	result, err := search.Convert("custom", search.Query{Operation: f.Operation, Limit: 20, MaxChars: 50000}, op.Response, f.Sample)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, result)
}
