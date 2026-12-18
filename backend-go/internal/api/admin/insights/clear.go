package insights

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/insights"
)

func clearHandler(store *insights.Store, chat bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		common.NoStore(c)
		var body struct {
			Confirm string `json:"confirm"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的清空确认: " + err.Error()})
			return
		}
		if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "清空请求只能包含一个 JSON 对象"})
			return
		}
		clear := store.ClearMaterials
		if chat {
			clear = store.ClearChat
		}
		if err := clear(c.Request.Context(), body.Confirm); err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, insights.ErrInvalidConfirmation):
				status = http.StatusBadRequest
			case errors.Is(err, insights.ErrBusy):
				status = http.StatusConflict
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}
