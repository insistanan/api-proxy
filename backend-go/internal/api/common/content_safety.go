package common

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/safety/pipeline"
	"net/http"
)

func WriteAttachedContentSafetyError(c *gin.Context, err error) error {
	payload, encodeErr := pipeline.ContentSafetyJSON(ProxyContext(c), err)
	if encodeErr != nil {
		return encodeErr
	}
	c.JSON(http.StatusForbidden, payload)
	return nil
}
func WriteAttachedStreamError(c *gin.Context, err error) error {
	return writeAttachedSafetyStream(c, err, false)
}
func WriteAttachedStreamHookError(c *gin.Context, err error) error {
	return writeAttachedSafetyStream(c, err, true)
}
func writeAttachedSafetyStream(c *gin.Context, err error, hook bool) error {
	body, encodeErr := pipeline.ContentSafetySSE(ProxyContext(c), err, hook)
	if encodeErr != nil {
		return encodeErr
	}
	c.Header("Content-Type", "text/event-stream")
	return WriteStream(c.Writer, c.Writer, body)
}
