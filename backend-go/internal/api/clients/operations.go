package clients

import (
	"errors"
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/piagent"
)

type SkillsAPI struct{ service *clients.SkillsAPI }

func NewSkillsAPI(service *clients.SkillsAPI) *SkillsAPI { return &SkillsAPI{service: service} }

func respondClientOperationError(c *gin.Context, err error) {
	var operation *clients.ClientOperationError
	var fileError *clients.ClientFileError
	var inputError *clients.ClientInputError
	if errors.As(err, &fileError) || filetxn.Committed(err) || errors.Is(err, filetxn.ErrConflict) {
		respondClientFileError(c, err)
		return
	}
	if errors.As(err, &inputError) {
		c.JSON(400, gin.H{"error": err.Error()})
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
		body := gin.H{"error": err.Error()}
		if operation.Code != "" {
			body["code"] = operation.Code
		}
		c.JSON(status, body)
		return
	}
	switch {
	case errors.Is(err, piagent.ErrLocked):
		c.JSON(423, gin.H{"error": err.Error()})
	case errors.Is(err, piagent.ErrRevisionRequired):
		c.JSON(428, gin.H{"error": err.Error(), "code": "revision_required"})
	case errors.Is(err, piagent.ErrRevisionMismatch):
		c.JSON(409, gin.H{"error": "配置文件已被外部修改，请刷新后重试", "code": "revision_conflict"})
	default:
		c.JSON(500, gin.H{"error": err.Error()})
	}
}
