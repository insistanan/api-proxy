package settings

import (
	"errors"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/management/modelsuggestions"
)

func GetModelSuggestions(store *modelsuggestions.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "模型建议存储未初始化"})
			return
		}
		entries, err := store.List(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "读取模型建议失败: " + err.Error()})
			return
		}
		common.NoStore(c)
		c.JSON(http.StatusOK, entries)
	})
}

func SaveModelSuggestions(store *modelsuggestions.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "模型建议存储未初始化"})
			return
		}
		var entries []modelsuggestions.Entry
		if err := common.BindJSON(c, &entries); err != nil || entries == nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "模型建议必须是列表"})
			return
		}
		saved, err := store.Save(c.Request.Context(), entries)
		if errors.Is(err, modelsuggestions.ErrInvalid) {
			c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "保存模型建议失败: " + err.Error()})
			return
		}
		c.JSON(http.StatusOK, saved)
	})
}
