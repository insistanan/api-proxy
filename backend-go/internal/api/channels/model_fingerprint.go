package channels

import (
	"errors"
	"net/http"
	"strconv"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/management/modelfingerprint"
)

// RegisterModelFingerprintRoutes 注册后台检测及查询、停止接口。
func RegisterModelFingerprintRoutes(group common.Router, service *modelfingerprint.Service, jobs *modelfingerprint.Jobs) {
	group.Post("/channels/{id}/fingerprint", common.Handle(func(c *common.Context) {
		var input modelfingerprint.Request
		if !common.BindJSONOrError(c, &input, "请提供有效的模型和采样目标") {
			return
		}
		target, err := service.Prepare(c.Param("id"), input)
		if err != nil {
			respondFingerprintError(c, err)
			return
		}
		task, err := jobs.Start(target)
		common.WriteJSON(c, http.StatusAccepted, task, err, respondFingerprintError)
	}))
	group.Get("/channels/{id}/fingerprint", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		task, err := jobs.Latest(c.Param("id"))
		common.WriteJSON(c, http.StatusOK, task, err, respondFingerprintError)
	}))
	group.Post("/channels/{id}/fingerprint/{taskId}/retry", common.Handle(func(c *common.Context) {
		task, err := jobs.RetryFailed(c.Param("id"), c.Param("taskId"))
		common.WriteJSON(c, http.StatusAccepted, task, err, respondFingerprintError)
	}))
	group.Post("/channels/{id}/fingerprint/{taskId}/samples/{sampleIndex}/retry", common.Handle(func(c *common.Context) {
		index, err := strconv.Atoi(c.Param("sampleIndex"))
		if err != nil || index < 0 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "样本序号无效"})
			return
		}
		task, err := jobs.Retry(c.Param("id"), c.Param("taskId"), index)
		common.WriteJSON(c, http.StatusAccepted, task, err, respondFingerprintError)
	}))
	group.Delete("/channels/{id}/fingerprint/{taskId}", common.Handle(func(c *common.Context) {
		task, err := jobs.Cancel(c.Param("id"), c.Param("taskId"))
		common.WriteJSON(c, http.StatusOK, task, err, respondFingerprintError)
	}))
}

func respondFingerprintError(c *common.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, modelfingerprint.ErrInvalidInput):
		status = http.StatusBadRequest
	case errors.Is(err, modelfingerprint.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, modelfingerprint.ErrConflict), errors.Is(err, modelfingerprint.ErrTaskRunning):
		status = http.StatusConflict
	case errors.Is(err, modelfingerprint.ErrTaskCapacity):
		status = http.StatusTooManyRequests
	case errors.Is(err, modelfingerprint.ErrClosed):
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}
