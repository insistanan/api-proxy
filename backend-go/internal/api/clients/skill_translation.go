package clients

import (
	"errors"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

type SkillTranslationAPI struct {
	service     *clients.SkillsAPI
	translate   clients.SkillTranslator
	redactError func(string) string
}

func NewSkillTranslationAPI(service *clients.SkillsAPI, translate clients.SkillTranslator, redactError func(string) string) *SkillTranslationAPI {
	return &SkillTranslationAPI{service: service, translate: translate, redactError: redactError}
}

func (api *SkillTranslationAPI) Status(c *common.Context) {
	c.JSON(200, map[string]any{"task": api.service.SkillTranslationStatus()})
}

func (api *SkillTranslationAPI) Cancel(c *common.Context) {
	task, err := api.service.CancelSkillTranslation(c.Param("taskId"))
	common.WriteJSON(c, 202, map[string]any{"task": task}, err, respondSkillTranslationError)
}

func (api *SkillTranslationAPI) Start(c *common.Context) {
	var req clients.SkillTranslationRequest
	if !common.BindJSONOrError(c, &req, "翻译请求无效") {
		return
	}
	task, err := api.service.StartSkillTranslation(req, api.translate, api.redactError)
	common.WriteJSON(c, 202, map[string]any{"task": task}, err, respondSkillTranslationError)
}

func respondSkillTranslationError(c *common.Context, err error) {
	status := 500
	var inputErr *clients.ClientInputError
	switch {
	case errors.As(err, &inputErr):
		status = 400
	case errors.Is(err, clients.ErrSkillTranslationClosed):
		status = 503
	case errors.Is(err, clients.ErrSkillTranslationChanged), errors.Is(err, clients.ErrSkillTranslationRunning),
		errors.Is(err, clients.ErrSkillTranslationEmpty), errors.Is(err, clients.ErrSelectedSkillsComplete):
		status = 409
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}
