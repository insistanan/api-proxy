package common

import (
	"context"
	"mime/multipart"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"insistanan/api-proxy/internal/infra/middleware"
)

// Router 让装配层只依赖接入层公开的路由契约。
type Router = chi.Router

func NewRouter() Router {
	r := chi.NewRouter()
	// 按已解码的路径匹配，保留原始 URL 供代理读取。
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			chi.RouteContext(r.Context()).RoutePath = r.URL.Path
			next.ServeHTTP(w, r)
		})
	})
	return r
}

// ServeInternal 为进程内重新进入网关的请求隔离路由栈和业务状态，保留调用方的超时与取消。
func ServeInternal(handler http.Handler, w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if chi.RouteContext(ctx) != nil {
		ctx = context.WithValue(ctx, chi.RouteCtxKey, (*chi.Context)(nil))
	}
	// 业务状态在路由匹配后创建，避免路由池的父上下文持有内部请求正文。
	if ctx.Value(requestStateKey{}) != nil {
		ctx = context.WithValue(ctx, requestStateKey{}, (*HTTPRequestState)(nil))
	}
	handler.ServeHTTP(w, r.WithContext(ctx))
}

// Context 是交付层对当前请求与响应的视图，业务状态保存在请求上下文中。
type Context struct {
	Writer  *middleware.Response
	Request *http.Request
	query   url.Values
}

// Handle 将交付函数适配到标准 HTTP 入口。仅有状态码的响应在返回时提交。
func Handle(fn func(*Context)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		response := middleware.Track(w)
		fn(&Context{Writer: response, Request: r})
		if !response.Written() {
			response.WriteHeader(response.Status())
		}
	}
}

// RequireService 在注册路由时确定可选服务是否就绪，正常路径不增加中间件。
func RequireService(available bool, message string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if available {
			return next
		}
		return Handle(func(c *Context) {
			c.JSON(http.StatusServiceUnavailable, map[string]string{"error": message})
		})
	}
}

func (c *Context) Param(key string) string { return c.Request.PathValue(key) }
func (c *Context) Query(key string) string { return c.DefaultQuery(key, "") }
func (c *Context) DefaultQuery(key, fallback string) string {
	if value, ok := c.GetQuery(key); ok {
		return value
	}
	return fallback
}
func (c *Context) GetQuery(key string) (string, bool) {
	if c.query == nil {
		c.query = c.Request.URL.Query()
	}
	return c.query.Get(key), c.query.Has(key)
}
func (c *Context) FormFile(key string) (*multipart.FileHeader, error) {
	file, header, err := c.Request.FormFile(key)
	if err != nil {
		return nil, err
	}
	return header, file.Close()
}
func (c *Context) Header(key, value string) {
	if value == "" {
		c.Writer.Header().Del(key)
		return
	}
	c.Writer.Header().Set(key, value)
}
func (c *Context) Status(status int)          { c.Writer.SetStatus(status) }
func (c *Context) JSON(status int, value any) { c.Writer.JSON(status, value) }
func (c *Context) Data(status int, contentType string, body []byte) {
	c.Writer.Data(status, contentType, body)
}
