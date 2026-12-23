package common

import (
	"net/http"

	"insistanan/api-proxy/internal/safety/pipeline"
)

func WriteAttachedContentSafetyError(c *Context, err error) error {
	payload, encodeErr := pipeline.ContentSafetyJSON(ProxyContext(c), err)
	if encodeErr != nil {
		return encodeErr
	}
	c.JSON(http.StatusForbidden, payload)
	return nil
}
func WriteAttachedStreamError(c *Context, err error) error {
	return writeAttachedSafetyStream(c, err, false)
}
func WriteAttachedStreamHookError(c *Context, err error) error {
	return writeAttachedSafetyStream(c, err, true)
}
func writeAttachedSafetyStream(c *Context, err error, hook bool) error {
	body, encodeErr := pipeline.ContentSafetySSE(ProxyContext(c), err, hook)
	if encodeErr != nil {
		return encodeErr
	}
	c.Header("Content-Type", "text/event-stream")
	return WriteStream(c.Writer, c.Writer, body)
}
