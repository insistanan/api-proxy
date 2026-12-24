package claudesdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

func (d *Driver) initAndVerify(ctx context.Context, s *claudeSession, requestedModel, requestedLevel string, checkSkill bool) (agentflow.SessionIdentity, error) {
	var empty agentflow.SessionIdentity
	resp, err := s.control(ctx, map[string]any{"subtype": "initialize"})
	if err != nil {
		return empty, fmt.Errorf("初始化 Claude Code 会话失败：%w", err)
	}
	var initData sdkInitResponse
	if len(resp.Response) > 0 {
		if err := json.Unmarshal(resp.Response, &initData); err != nil {
			return empty, fmt.Errorf("解析 Claude Code 初始化响应失败：%w", err)
		}
	}
	hasSkill := false
	for _, cmd := range initData.Commands {
		if cmd.Name == skillName {
			hasSkill = true
			break
		}
	}
	if checkSkill && d.skillPaths != nil {
		if _, err := d.skillPaths(ctx); err != nil {
			return empty, err
		}
		if !hasSkill {
			return empty, errors.New("Claude Code 当前工作区未加载已启用的编排 Skill")
		}
	}

	s.mu.Lock()
	s.models = initData.Models
	s.hasSkill = hasSkill
	s.mu.Unlock()

	actualModel, actualLevel, err := s.readEffectiveConfig(ctx)
	if err != nil {
		return empty, err
	}

	s.mu.Lock()
	s.curModel, s.curLevel = actualModel, actualLevel
	s.mu.Unlock()
	actualModel, actualLevel, err = s.configure(ctx, requestedModel, requestedLevel, false)
	return agentflow.SessionIdentity{SessionID: s.id, Model: actualModel, ThinkingLevel: actualLevel}, err
}

func (s *claudeSession) readEffectiveConfig(ctx context.Context) (string, string, error) {
	resp, err := s.control(ctx, map[string]any{"subtype": "get_context_usage"})
	if err != nil {
		return "", "", fmt.Errorf("核对 Claude Code 当前模型失败：%w", err)
	}
	var usage struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(resp.Response, &usage) != nil || strings.TrimSpace(usage.Model) == "" {
		return "", "", errors.New("无法确认 Claude Code 当前模型配置")
	}
	level, err := s.effectiveEffort(ctx)
	return qualifyModel(usage.Model), level, err
}

func (s *claudeSession) effectiveEffort(ctx context.Context) (string, error) {
	resp, err := s.control(ctx, map[string]any{"subtype": "get_settings"})
	if err != nil {
		return "", fmt.Errorf("核对 Claude Code 思考等级失败：%w", err)
	}
	var settings struct {
		Effective *struct {
			EffortLevel string `json:"effortLevel"`
		} `json:"effective"`
	}
	if json.Unmarshal(resp.Response, &settings) != nil || settings.Effective == nil {
		return "", errors.New("无法确认 Claude Code 生效设置")
	}
	return firstNonEmpty(settings.Effective.EffortLevel, agentflow.DefaultThinkingLevel), nil
}

func (s *claudeSession) supportedEffortsLocked(rawModel string) []string {
	stripped := stripProvider(rawModel)
	for _, m := range s.models {
		if m.ResolvedModel == stripped || m.Value == stripped {
			return m.SupportedEffortLevels
		}
	}
	return nil
}

func (s *claudeSession) configure(ctx context.Context, requestedModel, requestedLevel string, keep bool) (string, string, error) {
	s.mu.Lock()
	curModel, curLevel := s.curModel, s.curLevel
	s.mu.Unlock()
	if keep {
		return curModel, curLevel, nil
	}
	targetModel := firstNonEmpty(requestedModel, curModel)
	if targetModel != "" && !strings.Contains(targetModel, "/") {
		return curModel, curLevel, errors.New("Claude Code 模型须使用 provider/model 格式")
	}
	if targetModel != "" && targetModel != curModel {
		rawTarget := stripProvider(targetModel)
		if _, err := s.control(ctx, map[string]any{"subtype": "set_model", "model": rawTarget}); err != nil {
			return curModel, curLevel, fmt.Errorf("切换 Claude Code 模型失败：%w", err)
		}
		actual, level, err := s.readEffectiveConfig(ctx)
		if err != nil {
			return "", "", err
		}
		curLevel = level
		if actual != targetModel {
			return actual, curLevel, fmt.Errorf("Claude Code 切换后实际模型为 %s，输入未发送", actual)
		}
		curModel = actual
	}

	targetLevel := strings.TrimSpace(requestedLevel)
	if targetLevel == "" || targetLevel == agentflow.DefaultThinkingLevel {
		s.mu.Lock()
		s.curModel, s.curLevel = curModel, curLevel
		s.mu.Unlock()
		return curModel, curLevel, nil
	}

	s.mu.Lock()
	supported := s.supportedEffortsLocked(curModel)
	s.mu.Unlock()
	if len(supported) > 0 && !slices.Contains(supported, targetLevel) {
		return curModel, curLevel, fmt.Errorf("Claude Code 当前模型不支持思考等级 %s，可用等级：%v", targetLevel, supported)
	}
	if targetLevel != curLevel {
		if _, err := s.control(ctx, map[string]any{
			"subtype":  "apply_flag_settings",
			"settings": map[string]any{"effortLevel": targetLevel},
		}); err != nil {
			return curModel, curLevel, fmt.Errorf("设置 Claude Code 思考等级失败：%w", err)
		}
		actual, err := s.effectiveEffort(ctx)
		if err != nil {
			return curModel, "", err
		}
		curLevel = actual
		if curLevel != targetLevel {
			return curModel, curLevel, fmt.Errorf("Claude Code 实际思考等级为 %s，输入未发送", curLevel)
		}
	}

	s.mu.Lock()
	s.curModel, s.curLevel = curModel, curLevel
	s.mu.Unlock()
	return curModel, curLevel, nil
}
