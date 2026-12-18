package insights

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/insights"
)

func getStatus(store *insights.Store, extractor *insights.Extractor) gin.HandlerFunc {
	return func(c *gin.Context) {
		common.NoStore(c)
		status, err := store.Status(c.Request.Context(), time.Now())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		status.Extraction = extractor.Status()
		c.JSON(http.StatusOK, status)
	}
}
