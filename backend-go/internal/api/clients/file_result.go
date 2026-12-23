package clients

import (
	"context"
	"errors"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func respondClientFileError(c *common.Context, err error) {
	var revisionErr *clients.ClientRevisionError
	if errors.As(err, &revisionErr) {
		if errors.Is(err, filetxn.ErrRevisionRequired) {
			c.JSON(http.StatusPreconditionRequired, map[string]any{"error": "保存需要读取时的 revision，请刷新配置", "code": "revision_required"})
		} else {
			c.JSON(http.StatusConflict, map[string]any{"error": filetxn.ErrConflict.Error(), "code": "revision_conflict"})
		}
		return
	}
	var inputErr *clients.ClientInputError
	if errors.As(err, &inputErr) {
		c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	status := http.StatusInternalServerError
	body := map[string]any{"error": err.Error(), "committed": filetxn.Committed(err)}
	if filetxn.Committed(err) {
		body["error"] = err.Error() + "；已有文件写入，请刷新核对实际状态后再操作"
		body["code"] = "CLIENT_FILES_COMMITTED"
	}
	if !filetxn.Committed(err) && errors.Is(err, filetxn.ErrConflict) {
		status = http.StatusConflict
		body["code"] = "revision_conflict"
	}
	if errors.Is(err, filetxn.ErrRevisionRequired) {
		status = http.StatusPreconditionRequired
		body["code"] = "revision_required"
	}
	if !filetxn.Committed(err) && clients.IsClientEditError(err) {
		status = http.StatusBadRequest
	}
	var partial *filetxn.CommitError
	if errors.As(err, &partial) {
		body["completedFiles"] = partial.Files
	}
	c.JSON(status, body)
}

func respondClientReadError(c *common.Context, err error) {
	var fileErr *clients.ClientFileError
	if errors.As(err, &fileErr) {
		respondClientFileError(c, err)
		return
	}

	respondClientInternalError(c, err)
}

func respondClientInternalError(c *common.Context, err error) {
	c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
}

func clientBadRequest(c *common.Context, err error) {
	c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
}

func readClientData[T any](read func() (T, error), onError func(*common.Context, error)) http.HandlerFunc {
	return common.JSONQuery(func(context.Context) (T, error) { return read() }, onError)
}

func saveSettings[T any](invalidRequest string, save func(T) (map[string]any, error)) http.HandlerFunc {
	return common.JSONBody(http.StatusOK, func(c *common.Context, req any) bool {
		return common.BindJSONOrError(c, req, invalidRequest)
	}, func(_ *common.Context, req T) (map[string]any, error) {
		result, err := save(req)
		if err == nil {
			result["success"] = true
		}
		return result, err
	}, respondClientFileError)
}
