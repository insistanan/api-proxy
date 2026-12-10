package common

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
)

type JSONError func(*gin.Context, error)

func NoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
}

func WriteJSON(c *gin.Context, status int, value any, err error, fail JSONError) {
	if err != nil {
		fail(c, err)
	} else if status == http.StatusNoContent {
		c.Status(status)
	} else {
		c.JSON(status, value)
	}
}

func JSONHandler[T any](status int, run func(*gin.Context) (T, error), fail JSONError) gin.HandlerFunc {
	return func(c *gin.Context) {
		value, err := run(c)
		WriteJSON(c, status, value, err, fail)
	}
}

func JSONQuery[T any](read func(context.Context) (T, error), fail JSONError) gin.HandlerFunc {
	return JSONHandler(http.StatusOK, func(c *gin.Context) (T, error) {
		return read(c.Request.Context())
	}, fail)
}

func JSONBody[I, T any](status int, bind func(*gin.Context, any) bool, run func(*gin.Context, I) (T, error), fail JSONError) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input I
		if bind(c, &input) {
			value, err := run(c, input)
			WriteJSON(c, status, value, err, fail)
		}
	}
}
