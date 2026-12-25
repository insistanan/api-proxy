package pirpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"insistanan/api-proxy/internal/management/agentflow"
)

// state 不从请求参数补全缺失字段；Pi 可能将请求的等级调整为另一个值。
func (s *rpcSession) state(ctx context.Context) (agentflow.SessionIdentity, error) {
	var empty agentflow.SessionIdentity
	resp, err := s.call(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return empty, err
	}
	var state struct {
		SessionID     string `json:"sessionId"`
		ThinkingLevel string `json:"thinkingLevel"`
		Model         struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
		} `json:"model"`
	}
	if err := json.Unmarshal(resp.Data, &state); err != nil {
		return empty, fmt.Errorf("解析 Pi 会话状态失败：%w", err)
	}
	if state.SessionID != s.id || state.Model.Provider == "" || state.Model.ID == "" || state.ThinkingLevel == "" || state.ThinkingLevel == "default" {
		return empty, errors.New("Pi 会话身份或实际模型配置无效")
	}
	return agentflow.SessionIdentity{SessionID: s.id, Model: state.Model.Provider + "/" + state.Model.ID, ThinkingLevel: state.ThinkingLevel}, nil
}

func (s *rpcSession) requireLevel(ctx context.Context, level string) error {
	resp, err := s.call(ctx, map[string]any{"type": "get_available_thinking_levels"})
	if err != nil {
		return fmt.Errorf("读取 Pi 模型思考等级失败：%w", err)
	}
	var data struct {
		Levels []string `json:"levels"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return fmt.Errorf("解析 Pi 模型思考等级失败：%w", err)
	}
	if !slices.Contains(data.Levels, level) {
		return fmt.Errorf("Pi 当前模型不支持思考等级 %s，可用等级：%v", level, data.Levels)
	}
	return nil
}

// configure 每次写配置后核对原生状态。已满足要求时不重复写会话记录。
func (s *rpcSession) configure(ctx context.Context, model, level string, keep bool) (agentflow.SessionIdentity, error) {
	actual, err := s.state(ctx)
	if err != nil || keep {
		return actual, err
	}
	if model == "" {
		model = actual.Model
	}
	if actual.Model != model {
		provider, id, ok := agentflow.SplitModel(model)
		if !ok {
			return actual, errors.New("Pi 模型须使用 provider/model 格式")
		}
		if _, err := s.call(ctx, map[string]any{"type": "set_model", "provider": provider, "modelId": id}); err != nil {
			return actual, fmt.Errorf("切换 Pi 模型失败：%w", err)
		}
		updated, err := s.state(ctx)
		if err != nil {
			return actual, err
		}
		actual = updated
		if actual.Model != model {
			return actual, fmt.Errorf("Pi 切换后实际模型为 %s，输入未发送", actual.Model)
		}
	}
	if level == "" || level == "default" {
		return actual, nil
	}
	if err := s.requireLevel(ctx, level); err != nil {
		return actual, err
	}
	if actual.ThinkingLevel != level {
		if _, err := s.call(ctx, map[string]any{"type": "set_thinking_level", "level": level}); err != nil {
			return actual, fmt.Errorf("设置 Pi 思考等级失败：%w", err)
		}
		updated, err := s.state(ctx)
		if err != nil {
			return actual, err
		}
		actual = updated
	}
	if actual.Model != model || actual.ThinkingLevel != level {
		return actual, fmt.Errorf("Pi 实际配置与请求不符，当前为 %s / %s，输入未发送", actual.Model, actual.ThinkingLevel)
	}
	return actual, nil
}
