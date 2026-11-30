package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestReleaseRequestDataRunsAfterMiddlewareAndRecovery(t *testing.T) {
	for _, panicRequest := range []bool{false, true} {
		t.Run(map[bool]string{false: "正常返回", true: "异常恢复"}[panicRequest], func(t *testing.T) {
			engine := gin.New()
			engine.Use(ReleaseRequestData(), gin.CustomRecovery(func(c *gin.Context, _ interface{}) {
				c.AbortWithStatus(http.StatusInternalServerError)
			}))
			var finished *gin.Context
			engine.Use(func(c *gin.Context) {
				defer func() {
					require.NotNil(t, c.Request, "其他中间件收尾时仍需要请求")
					require.Equal(t, "snapshot", c.GetString("session"))
				}()
				c.Next()
			})
			engine.POST("/", func(c *gin.Context) {
				finished = c
				c.Set("session", "snapshot")
				if panicRequest {
					panic("request failed")
				}
				c.Status(http.StatusNoContent)
			})
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("body")))
			expected := http.StatusNoContent
			if panicRequest {
				expected = http.StatusInternalServerError
			}
			require.Equal(t, expected, response.Code)
			require.NotNil(t, finished)
			require.Nil(t, finished.Request)
			require.Nil(t, finished.Keys)
		})
	}
}
