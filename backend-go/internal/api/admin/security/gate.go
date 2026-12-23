// Package security 提供命令审核与决策管理接口。
package security

import (
	"errors"
	"net/http"
	"strconv"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// GetGateChannels 返回命令审批可选渠道和已有模型配置，不实际调用上游。
func GetGateChannels(gate *pipeline.CmdGate) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		channels, err := gate.ChannelOptions(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, map[string]any{"channels": channels})
	})
}

// GetGatePending 返回当前等待用户决定的危险命令待确认列表。
// 前端全局轮询此端点驱动通知卡片。
func GetGatePending(gate *pipeline.CmdGate) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if gate == nil {
			c.JSON(http.StatusOK, map[string]any{"enabled": false, "pending": []sensitive.GatePending{}})
			return
		}
		enabled := gate.Enabled()
		pending, err := gate.ListPending()
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "查询待确认列表失败"})
			return
		}
		if pending == nil {
			pending = []sensitive.GatePending{}
		}
		c.JSON(http.StatusOK, map[string]any{"enabled": enabled, "pending": pending})
	})
}

// DecideGatePending 处理用户对一条待确认记录的放行/拦截决定。
// 幂等：记录已结束（不存在或已 resolved）返回 404 语义的 ok=false。
func DecideGatePending(gate *pipeline.CmdGate) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if gate == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "AI 闸门未装配"})
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的待确认 ID"})
			return
		}
		var req struct {
			Decision string `json:"decision"`
		}
		if common.BindJSON(c, &req) != nil || req.Decision == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的请求参数"})
			return
		}
		pending, ok, decideErr := gate.Decide(id, req.Decision)
		if decideErr != nil {
			respondGateError(c, decideErr)
			return
		}
		if !ok {
			c.JSON(http.StatusNotFound, map[string]any{"error": "待确认记录不存在或已结束"})
			return
		}
		c.JSON(http.StatusOK, map[string]any{"pending": pending})
	})
}

// ListGateDecisions 返回全部会话级白/黑名单决定。
func ListGateDecisions(gate *pipeline.CmdGate) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if gate == nil {
			c.JSON(http.StatusOK, map[string]any{"decisions": []sensitive.GateDecision{}})
			return
		}
		decisions, err := gate.ListDecisions()
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "查询会话名单失败"})
			return
		}
		if decisions == nil {
			decisions = []sensitive.GateDecision{}
		}
		c.JSON(http.StatusOK, map[string]any{"decisions": decisions})
	})
}

// RemoveGateDecisions 解除指定会话的全部名单决定。
func RemoveGateDecisions(gate *pipeline.CmdGate) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if gate == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "AI 闸门未装配"})
			return
		}
		conversationID := c.Param("conversationId")
		if conversationID == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "会话 ID 不能为空"})
			return
		}
		var commandHashes []string
		if hash := c.Query("commandHash"); hash != "" {
			commandHashes = append(commandHashes, hash)
		}
		removed, err := gate.RemoveDecisions(conversationID, commandHashes...)
		common.WriteJSON(c, http.StatusOK, map[string]any{"removed": removed}, err, respondGateError)
	})
}

// AddGateDecision 手动写入会话级白/黑名单决定（拦截记录页的「移入名单」操作）。
func AddGateDecision(gate *pipeline.CmdGate) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if gate == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "AI 闸门未装配"})
			return
		}
		var req struct {
			ConversationID string `json:"conversationId"`
			Decision       string `json:"decision"`
			Rule           string `json:"rule"`
			Command        string `json:"command"`
			CommandHash    string `json:"commandHash"`
		}
		if common.BindJSON(c, &req) != nil || req.ConversationID == "" || req.Decision == "" || req.CommandHash == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的请求参数"})
			return
		}
		if req.Decision != sensitive.GateDecisionAllow && req.Decision != sensitive.GateDecisionBlock {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的名单决定 " + req.Decision})
			return
		}
		decision, err := gate.AddDecision(req.ConversationID, req.Decision, req.Rule, req.Command, req.CommandHash)
		common.WriteJSON(c, http.StatusOK, map[string]any{"decision": decision}, err, respondGateError)
	})
}

func respondGateError(c *common.Context, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, sensitive.ErrGateInvalidInput) {
		status = http.StatusBadRequest
	}
	if errors.Is(err, sensitive.ErrGateStoreClosed) {
		status = http.StatusServiceUnavailable
	}
	if errors.Is(err, sensitive.ErrGateConflict) {
		status = http.StatusConflict
	}
	if errors.Is(err, sensitive.ErrGatePendingNotFound) {
		status = http.StatusNotFound
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}
