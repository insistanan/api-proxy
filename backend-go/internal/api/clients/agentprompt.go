package clients

import (
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/api/common"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetAgentPrompt() gin.HandlerFunc {
	return common.JSONHandler(200, func(c *gin.Context) (clients.AgentPromptFileResponse, error) {
		return clients.GetAgentPrompt(c.Param("agent"))
	}, respondAgentPromptError)
}

func SaveAgentPrompt() gin.HandlerFunc {
	return func(c *gin.Context) {
		agent := c.Param("agent")
		if !clients.SupportsAgentPrompt(agent) {
			c.JSON(400, gin.H{"error": fmt.Sprintf("不支持的智能体: %s", agent)})
			return
		}
		var req clients.SaveAgentPromptRequest
		if !common.BindJSON(c, &req, "提示词保存请求无效") {
			return
		}
		result, err := clients.SaveAgentPrompt(agent, req)
		common.WriteJSON(c, 200, result, err, respondAgentPromptError)
	}
}

// ApplyAgentPromptToAll 把同一份提示词写入全部受支持智能体，逐项返回结果。
func ApplyAgentPromptToAll() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Content *string `json:"content"`
		}
		if !common.BindJSON(c, &req, "提示词批量写入请求无效") {
			return
		}
		if req.Content == nil {
			c.JSON(400, gin.H{"error": "必须提供 content"})
			return
		}
		result, err := clients.ApplyAgentPromptToAll(*req.Content)
		common.WriteJSON(c, 200, result, err, respondAgentPromptError)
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
