package proxycore

import (
	"insistanan/api-proxy/internal/storage/logger"
	"net/http"
)

func BindRequestLogID(c *ProxyContext) string {
	if c == nil {
		return logger.NewRequestID()
	}
	if c.State.RequestID == "" {
		c.State.RequestID = logger.RequestIDFromContext(c.Request.Context())
		if c.State.RequestID == "" {
			c.State.RequestID = logger.NewRequestID()
		}
	}
	c.Request = c.Request.WithContext(logger.ContextWithRequestID(c.Request.Context(), c.State.RequestID))
	return c.State.RequestID
}

func AttachRequestLogID(c *ProxyContext, req *http.Request) *http.Request {
	if req == nil {
		return req
	}
	requestID := RequestLogID(c)
	if requestID == "" {
		return req
	}
	ctx := logger.ContextWithRequestID(req.Context(), requestID)
	if c != nil && c.Request != nil {
		ctx = logger.ContextWithAttemptID(ctx, logger.AttemptIDFromContext(c.Request.Context()))
		if policy, ok := logger.CapturePolicyFromContext(c.Request.Context()); ok {
			ctx = logger.ContextWithCapturePolicy(ctx, policy)
		}
	}
	return req.WithContext(ctx)
}

func RequestLogID(c *ProxyContext) string {
	if c == nil {
		return ""
	}
	if c.State.RequestID != "" {
		return c.State.RequestID
	}
	if c.Request != nil {
		return logger.RequestIDFromContext(c.Request.Context())
	}
	return ""
}
