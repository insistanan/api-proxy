package clients

import (
	"context"
	"errors"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/clients/piroam"
	"insistanan/api-proxy/internal/infra/config"
)

func respondClientOperationError(c *common.Context, err error) {
	var operation *clients.ClientOperationError
	var fileError *clients.ClientFileError
	var revisionError *clients.ClientRevisionError
	var inputError *clients.ClientInputError
	if errors.As(err, &fileError) || errors.As(err, &revisionError) || filetxn.Committed(err) || errors.Is(err, filetxn.ErrConflict) || errors.Is(err, filetxn.ErrRevisionRequired) {
		respondClientFileError(c, err)
		return
	}
	if config.IsCommittedError(err) || errors.Is(err, config.ErrConfigConflict) || config.IsConfigError(err) {
		common.WriteSaveError(c, "保存设置失败", err)
		return
	}
	if errors.As(err, &inputError) {
		c.JSON(400, map[string]any{"error": err.Error()})
		return
	}
	if errors.As(err, &operation) {
		status := 500
		switch operation.Kind {
		case "invalid":
			status = 400
		case "missing":
			status = 404
		case "conflict":
			status = 409
		case "translation":
			status = 422
		case "remote":
			status = 502
		}
		body := map[string]any{"error": err.Error()}
		if operation.Code != "" {
			body["code"] = operation.Code
		}
		c.JSON(status, body)
		return
	}
	switch {
	case errors.Is(err, piagent.ErrLocked), errors.Is(err, piroam.ErrLocked):
		c.JSON(423, map[string]any{"error": err.Error()})
	case errors.Is(err, piagent.ErrRevisionRequired):
		c.JSON(428, map[string]any{"error": err.Error(), "code": "revision_required"})
	case errors.Is(err, piagent.ErrRevisionMismatch):
		c.JSON(409, map[string]any{"error": "配置文件已被外部修改，请刷新后重试", "code": "revision_conflict"})
	default:
		c.JSON(500, map[string]any{"error": err.Error()})
	}
}

func readOperation(run func(*common.Context) (any, error)) http.HandlerFunc {
	return common.JSONHandler(200, run, respondClientOperationError)
}

func bodyOperation[T any](invalid map[string]any, run func(*common.Context, T) (any, error)) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var req T
		if err := common.BindJSON(c, &req); err != nil {
			c.JSON(400, invalid)
			return
		}
		result, err := run(c, req)
		common.WriteJSON(c, 200, result, err, respondClientOperationError)
	})
}

func requestOperation[T any](invalid string, run func(T) (any, error)) http.HandlerFunc {
	return bodyOperation(map[string]any{"error": invalid}, func(_ *common.Context, req T) (any, error) {
		return run(req)
	})
}

func contextOperation[T any](invalid string, run func(context.Context, T) (any, error)) http.HandlerFunc {
	return bodyOperation(map[string]any{"error": invalid}, func(c *common.Context, req T) (any, error) {
		return run(c.Request.Context(), req)
	})
}
