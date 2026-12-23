package clients

import (
	"errors"
	"fmt"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

func GetAgentPrompt() http.HandlerFunc {
	return common.JSONHandler(200, func(c *common.Context) (clients.AgentPromptFileResponse, error) {
		return clients.GetAgentPrompt(c.Param("agent"))
	}, respondAgentPromptError)
}

func SaveAgentPrompt() http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		agent := c.Param("agent")
		if !clients.SupportsAgentPrompt(agent) {
			c.JSON(400, map[string]any{"error": fmt.Sprintf("不支持的智能体: %s", agent)})
			return
		}
		var req clients.SaveAgentPromptRequest
		if !common.BindJSONOrError(c, &req, "提示词保存请求无效") {
			return
		}
		result, err := clients.SaveAgentPrompt(agent, req)
		common.WriteJSON(c, 200, result, err, respondAgentPromptError)
	})
}

// ApplyAgentPromptToAll 把同一份提示词写入全部受支持智能体，逐项返回结果。
func ApplyAgentPromptToAll() http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var req struct {
			Content *string `json:"content"`
		}
		if !common.BindJSONOrError(c, &req, "提示词批量写入请求无效") {
			return
		}
		if req.Content == nil {
			c.JSON(400, map[string]any{"error": "必须提供 content"})
			return
		}
		result, err := clients.ApplyAgentPromptToAll(*req.Content)
		common.WriteJSON(c, 200, result, err, respondAgentPromptError)
	})
}

func respondAgentPromptError(c *common.Context, err error) {
	var writeErr *clients.AgentPromptWriteError
	if errors.As(err, &writeErr) {
		c.JSON(500, map[string]any{"error": err.Error(), "detail": writeErr.Detail})
		return
	}
	var inputErr *clients.ClientInputError
	var revisionErr *clients.ClientRevisionError
	var fileErr *clients.ClientFileError
	if errors.As(err, &inputErr) || errors.As(err, &revisionErr) || errors.As(err, &fileErr) {
		respondClientFileError(c, err)
		return
	}
	c.JSON(500, map[string]any{"error": err.Error()})
}
