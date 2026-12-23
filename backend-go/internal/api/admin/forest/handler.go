package forest

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"insistanan/api-proxy/internal/api/common"
	domain "insistanan/api-proxy/internal/management/forest"
)

func Register(parent common.Router, store *domain.Store) {
	r := parent.With(common.RequireService(store != nil, "个人森林不可用，请检查网关运行日志"))
	r.Get("/forest/world", forestReadAt(store.World))
	r.Post("/forest/visit", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, http.StatusNoContent, nil, store.Visit(c.Request.Context(), time.Now()), respondError)
	}))
	r.Post("/forest/trees/{id}/recover", forestTreeEdit(store.RecoverTree))
	r.Get("/forest/events", common.Handle(func(c *common.Context) {
		after, ok := nonnegative(c, c.DefaultQuery("after", "0"))
		if !ok {
			return
		}
		value, err := store.Events(c.Request.Context(), after)
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	}))
	r.Get("/forest/events/{id}", common.JSONHandler(http.StatusOK, func(c *common.Context) (domain.Event, error) {
		return store.Event(c.Request.Context(), c.Param("id"))
	}, respondError))
	r.Get("/forest/trees/{id}", withID(func(c *common.Context, id int64) {
		value, err := store.Tree(c.Request.Context(), id)
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	}))
	r.Get("/forest/scene", common.Handle(func(c *common.Context) {
		var since *int64
		if raw, exists := c.GetQuery("since"); exists {
			value, ok := nonnegative(c, raw)
			if !ok {
				return
			}
			since = &value
		}
		value, err := store.Scene(c.Request.Context(), since)
		if err == nil && value == nil {
			c.Status(http.StatusNoContent)
			return
		}
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	}))
	r.Patch("/forest/trees/{id}", forestTreeEdit(store.EditTree))
	r.Get("/forest/days/{date}", common.Handle(func(c *common.Context) {
		after, ok := nonnegative(c, c.DefaultQuery("after", "0"))
		if !ok {
			return
		}
		value, err := store.Day(c.Request.Context(), c.Param("date"), after)
		common.WriteJSON(c, http.StatusOK, value, err, respondError)
	}))
	r.Post("/forest/timer", forestCommandAt(store.ChangeTimer))
	r.Post("/forest/auto-break", forestCommandAt(store.ChangeAutoBreak))
	r.Get("/forest/timer", forestReadAt(store.Timer))
	r.Post("/forest/ornaments/{id}", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, http.StatusNoContent, nil, store.Redeem(c.Request.Context(), c.Param("id"), time.Now()), respondError)
	}))
}

func forestReadAt[T any](read func(context.Context, time.Time) (T, error)) http.HandlerFunc {
	return common.JSONQuery(func(ctx context.Context) (T, error) { return read(ctx, time.Now()) }, respondError)
}

func forestCommandAt[I, T any](write func(context.Context, I, time.Time) (T, error)) http.HandlerFunc {
	return common.JSONBody(http.StatusOK, bind, func(c *common.Context, input I) (T, error) {
		return write(c.Request.Context(), input, time.Now())
	}, respondError)
}

func forestTreeEdit[I any](write func(context.Context, int64, I, time.Time) error) http.HandlerFunc {
	return withID(func(c *common.Context, id int64) {
		var input I
		if bind(c, &input) {
			common.WriteJSON(c, http.StatusNoContent, nil, write(c.Request.Context(), id, input, time.Now()), respondError)
		}
	})
}

func bind(c *common.Context, input any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	return common.BindJSONOrError(c, input, domain.ErrInvalid.Error())
}

func withID(handle func(*common.Context, int64)) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if id, ok := nonnegative(c, c.Param("id")); ok {
			handle(c, id)
		}
	})
}

func nonnegative(c *common.Context, raw string) (int64, bool) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		respondError(c, domain.ErrInvalid)
		return 0, false
	}
	return value, true
}

func respondError(c *common.Context, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		c.JSON(http.StatusNotFound, map[string]any{"error": err.Error()})
	case errors.Is(err, domain.ErrInvalid):
		c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
	case errors.Is(err, domain.ErrConflict):
		c.JSON(http.StatusConflict, map[string]any{"error": domain.ErrConflict.Error()})
	default:
		log.Printf("[Forest-API] 个人森林操作失败: %v", err)
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "个人森林操作失败，请查看网关运行日志"})
	}
}
