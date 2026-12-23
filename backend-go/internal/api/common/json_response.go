package common

import (
	"context"
	"net/http"
)

type JSONError func(*Context, error)

func NoStore(c *Context) {
	c.Header("Cache-Control", "no-store")
}

func NoStoreMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func WriteJSON(c *Context, status int, value any, err error, fail JSONError) {
	if err != nil {
		fail(c, err)
	} else if status == http.StatusNoContent {
		c.Status(status)
	} else {
		c.JSON(status, value)
	}
}

func JSONHandler[T any](status int, run func(*Context) (T, error), fail JSONError) http.HandlerFunc {
	return Handle(func(c *Context) {
		value, err := run(c)
		WriteJSON(c, status, value, err, fail)
	})
}

func JSONQuery[T any](read func(context.Context) (T, error), fail JSONError) http.HandlerFunc {
	return JSONHandler(http.StatusOK, func(c *Context) (T, error) {
		return read(c.Request.Context())
	}, fail)
}

func JSONBody[I, T any](status int, bind func(*Context, any) bool, run func(*Context, I) (T, error), fail JSONError) http.HandlerFunc {
	return Handle(func(c *Context) {
		var input I
		if bind(c, &input) {
			value, err := run(c, input)
			WriteJSON(c, status, value, err, fail)
		}
	})
}
