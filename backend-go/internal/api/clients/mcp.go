package clients

import (
	"errors"
	"fmt"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/mcpsync"
)

// MCPAPI 复用原生适配器管理统一列表；仅显式操作写入，不在启动或 Git 同步时分发。
type MCPAPI struct {
	service *mcpsync.Service
}

// NewMCPAPI 将已装配的 MCP 服务适配为 HTTP 接口。
func NewMCPAPI(service *mcpsync.Service) *MCPAPI {
	return &MCPAPI{service: service}
}

type mcpStateResponse struct {
	Revision string                   `json:"revision"`
	Servers  []mcpsync.Server         `json:"servers"`
	Agents   []mcpsync.AgentStatus    `json:"agents"`
	Detected []mcpsync.DetectedServer `json:"detected"`
}

type saveMCPRequest struct {
	Revision  *string            `json:"revision"`
	Servers   []mcpsync.Server   `json:"servers"`
	Adoptions []mcpsync.Adoption `json:"adoptions,omitempty"`
}

// Toggle 只切换一个应用中的一条 MCP，保留其它列表草稿和应用配置。
func (api *MCPAPI) Toggle() http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		var req struct {
			Revision      *string          `json:"revision"`
			AgentRevision *string          `json:"agentRevision"`
			Agent         mcpsync.AgentKey `json:"agent"`
			Server        mcpsync.Server   `json:"server"`
			Enabled       *bool            `json:"enabled"`
		}
		if err := common.BindJSON(c, &req); err != nil || req.Revision == nil || req.AgentRevision == nil || req.Enabled == nil {
			c.JSON(400, map[string]any{"error": "MCP 开关请求缺少版本、应用、配置或启用状态"})
			return
		}
		result, err := api.service.Toggle(mcpsync.ToggleRequest{Revision: *req.Revision, AgentRevision: *req.AgentRevision, Agent: req.Agent, Server: req.Server, Enabled: *req.Enabled})
		writeMCPResult(c, result, err, false)
	})
}

// List 返回统一列表、版本号与各智能体配置文件的状态。
func (api *MCPAPI) List() http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		state, err := api.service.State()
		if err != nil {
			c.JSON(500, map[string]any{"error": fmt.Sprintf("读取 MCP 列表失败: %v", err)})
			return
		}
		c.JSON(200, mcpStateResponse{Revision: state.Revision, Servers: state.Servers, Agents: state.Agents, Detected: state.Detected})
	})
}

// Save 校验并保存统一列表，然后分发到各智能体。
// 列表已保存但某个智能体写入失败时仍返回 200，由 agents[].ok 表达；
// 智能体配置无法解析时整体中止，不写入任何文件。
func (api *MCPAPI) Save() http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		var req saveMCPRequest
		if common.BindJSON(c, &req) != nil || req.Servers == nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "MCP 配置请求无效"})
			return
		}
		if req.Revision == nil {
			c.JSON(428, map[string]any{"error": "保存需要列表版本，请先刷新", "code": "revision_required"})
			return
		}

		result, err := api.service.Save(*req.Revision, req.Servers, req.Adoptions...)
		writeMCPResult(c, result, err, true)
	})
}

func writeMCPResult(c *common.Context, result mcpsync.SaveResult, err error, distributed bool) {
	switch {
	case err == nil:
		c.JSON(200, map[string]any{"success": true, "revision": result.Revision, "agents": result.Agents})
	case filetxn.Committed(err), errors.Is(err, filetxn.ErrConflict):
		respondClientFileError(c, err)
	case errors.Is(err, mcpsync.ErrInvalidServers):
		c.JSON(400, map[string]any{"error": err.Error()})
	case errors.Is(err, mcpsync.ErrRevisionConflict):
		c.JSON(409, map[string]any{"error": err.Error(), "code": "revision_conflict"})
	case errors.Is(err, mcpsync.ErrAgentConflict):
		c.JSON(409, map[string]any{"error": err.Error(), "code": "agent_config_conflict"})
	case distributed && errors.Is(err, mcpsync.ErrAgentPrepare):
		c.JSON(500, map[string]any{"error": err.Error(), "code": "agent_config_invalid"})
	default:
		c.JSON(500, map[string]any{"error": err.Error()})
	}
}
