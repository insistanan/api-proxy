package settings

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/management/modelsuggestions"
)

func GetModelSuggestions(store *modelsuggestions.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "模型建议存储未初始化"})
			return
		}
		entries, err := store.List(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取模型建议失败: " + err.Error()})
			return
		}
		common.NoStore(c)
		c.JSON(http.StatusOK, entries)
	}
}

func SaveModelSuggestions(store *modelsuggestions.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "模型建议存储未初始化"})
			return
		}
		var entries []modelsuggestions.Entry
		if err := c.ShouldBindJSON(&entries); err != nil || entries == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "模型建议必须是列表"})
			return
		}
		saved, err := store.Save(c.Request.Context(), entries)
		if errors.Is(err, modelsuggestions.ErrInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存模型建议失败: " + err.Error()})
			return
		}
		c.JSON(http.StatusOK, saved)
	}
}
