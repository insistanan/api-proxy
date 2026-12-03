package clients

import (
	"errors"
	"fmt"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetAgentPrompt() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := clients.GetAgentPrompt(c.Param("agent"))
		if err != nil {
			respondAgentPromptError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func SaveAgentPrompt() gin.HandlerFunc {
	return func(c *gin.Context) {
		agent := c.Param("agent")
		if !clients.SupportsAgentPrompt(agent) {
			c.JSON(400, gin.H{"error": fmt.Sprintf("不支持的智能体: %s", agent)})
			return
		}
		var req clients.SaveAgentPromptRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "提示词保存请求无效"})
			return
		}
		result, err := clients.SaveAgentPrompt(agent, req)
		if err != nil {
			respondAgentPromptError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func respondAgentPromptError(c *gin.Context, err error) {
	var writeErr *clients.AgentPromptWriteError
	if errors.As(err, &writeErr) {
		c.JSON(500, gin.H{"error": err.Error(), "detail": writeErr.Detail})
		return
	}
	var inputErr *clients.ClientInputError
	var revisionErr *clients.ClientRevisionError
	var fileErr *clients.ClientFileError
	if errors.As(err, &inputErr) || errors.As(err, &revisionErr) || errors.As(err, &fileErr) {
		respondClientFileError(c, err)
		return
	}
	c.JSON(500, gin.H{"error": err.Error()})
}
