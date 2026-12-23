package insights

import (
	"net/http"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/insights"
)

func getStatus(store *insights.Store, extractor *insights.Extractor) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		status, err := store.Status(c.Request.Context(), time.Now())
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		status.Extraction = extractor.Status()
		c.JSON(http.StatusOK, status)
	})
}
