package proxycore

import (
	"context"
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

type detachedCancellationContext struct {
	context.Context
	parent context.Context
}

func (detached detachedCancellationContext) Value(key any) any {
	if detached.parent == nil {
		return nil
	}
	return detached.parent.Value(key)
}

// DetachClientCancellation 保留父 context 的请求值，但 Done 不再跟随客户端取消。
// 图片已经完整写给浏览器后，上游 response.completed 仍可能携带 usage；
// 此时不能因为浏览器关闭 SSE 而中止已经开始的上游读取。
func DetachClientCancellation(parent context.Context) context.Context {
	if parent == nil {
		parent = context.Background()
	}
	return detachedCancellationContext{Context: context.Background(), parent: parent}
}
