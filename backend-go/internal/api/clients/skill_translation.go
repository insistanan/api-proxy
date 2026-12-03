package clients

import (
	"errors"

	"github.com/gin-gonic/gin"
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

func (api *SkillTranslationAPI) Status(c *gin.Context) {
	c.JSON(200, gin.H{"task": api.service.SkillTranslationStatus()})
}

func (api *SkillTranslationAPI) Cancel(c *gin.Context) {
	task, err := api.service.CancelSkillTranslation(c.Param("taskId"))
	if err != nil {
		respondSkillTranslationError(c, err)
		return
	}
	c.JSON(202, gin.H{"task": task})
}

func (api *SkillTranslationAPI) Start(c *gin.Context) {
	var req clients.SkillTranslationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "翻译请求无效"})
		return
	}
	task, err := api.service.StartSkillTranslation(req, api.translate, api.redactError)
	if err != nil {
		respondSkillTranslationError(c, err)
		return
	}
	c.JSON(202, gin.H{"task": task})
}

func respondSkillTranslationError(c *gin.Context, err error) {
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
	c.JSON(status, gin.H{"error": err.Error()})
}
