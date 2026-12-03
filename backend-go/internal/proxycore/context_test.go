package proxycore

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/safety/pipeline"
	"net/http"
	"net/http/httptest"
)

// 测试只实现交付端口；请求编排使用真实强类型状态。
type proxyTestResponse struct {
	c     *gin.Context
	state *ProxyContext
}

func (r *proxyTestResponse) JSON(status int, body any) { r.c.JSON(status, body) }
func (r *proxyTestResponse) Data(status int, contentType string, body []byte) {
	r.c.Data(status, contentType, body)
}
func (r *proxyTestResponse) Header(key, value string) { r.c.Header(key, value) }
func (r *proxyTestResponse) Status() int              { return r.c.Writer.Status() }
func (r *proxyTestResponse) Written() bool            { return r.c.Writer.Written() }
func (r *proxyTestResponse) SafetyError(err error, stream, hook bool) error {
	if !stream {
		payload, encodeErr := pipeline.ContentSafetyJSON(r.state, err)
		if encodeErr != nil {
			return encodeErr
		}
		r.c.JSON(http.StatusForbidden, payload)
		return nil
	}
	body, encodeErr := pipeline.ContentSafetySSE(r.state, err, hook)
	if encodeErr != nil {
		return encodeErr
	}
	_, writeErr := r.c.Writer.Write(body)
	return writeErr
}
func createProxyTestContext(w http.ResponseWriter) (*ProxyContext, *gin.Engine) {
	c, engine := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	response := &proxyTestResponse{c: c}
	state := NewProxyContext(c.Request, response)
	response.state = state
	return state, engine
}
func writeProxyTestData(c *ProxyContext, status int, contentType string, body []byte) {
	c.Data(status, contentType, body)
}
func writeProxyTestStatus(c *ProxyContext, status int) {
	c.Writer.(*proxyTestResponse).c.Status(status)
}
