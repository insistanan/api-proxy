package proxycore

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"insistanan/api-proxy/internal/safety/pipeline"
)

// 测试只实现交付端口；请求编排使用真实强类型状态。
type proxyTestResponse struct {
	w       http.ResponseWriter
	status  int
	written bool
	state   *ProxyContext
}

func (r *proxyTestResponse) JSON(status int, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	r.Data(status, "application/json; charset=utf-8", data)
}
func (r *proxyTestResponse) Data(status int, contentType string, body []byte) {
	r.Header("Content-Type", contentType)
	r.status, r.written = status, true
	r.w.WriteHeader(status)
	if _, err := r.w.Write(body); err != nil {
		panic(err)
	}
}
func (r *proxyTestResponse) Header(key, value string) { r.w.Header().Set(key, value) }
func (r *proxyTestResponse) Status() int              { return r.status }
func (r *proxyTestResponse) Written() bool            { return r.written }
func (r *proxyTestResponse) SafetyError(err error, stream, hook bool) error {
	if !stream {
		payload, encodeErr := pipeline.ContentSafetyJSON(r.state, err)
		if encodeErr != nil {
			return encodeErr
		}
		r.JSON(http.StatusForbidden, payload)
		return nil
	}
	body, encodeErr := pipeline.ContentSafetySSE(r.state, err, hook)
	if encodeErr != nil {
		return encodeErr
	}
	r.written = true
	_, writeErr := r.w.Write(body)
	return writeErr
}
func createProxyTestContext(w http.ResponseWriter) *ProxyContext {
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	response := &proxyTestResponse{w: w, status: http.StatusOK}
	state := NewProxyContext(req, response)
	response.state = state
	return state
}
func writeProxyTestData(c *ProxyContext, status int, contentType string, body []byte) {
	c.Data(status, contentType, body)
}
func writeProxyTestStatus(c *ProxyContext, status int) {
	c.Writer.(*proxyTestResponse).status = status
}
