package codexrpc

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

func (d *Driver) Send(ctx context.Context, req agentflow.SendRequest) (agentflow.SendReceipt, error) {
	var empty agentflow.SendReceipt
	if req.Client != d.ID() || strings.TrimSpace(req.SessionID) == "" || strings.TrimSpace(req.MessageID) == "" || strings.TrimSpace(req.Prompt) == "" {
		return empty, agentflow.RejectedError("send", "Codex 发送参数无效")
	}
	srv, err := d.ensureServer(ctx)
	if err != nil {
		return empty, agentflow.RejectedError("send", err.Error())
	}
	skillPath, err := d.loadedSkill(ctx, srv, filepath.Clean(req.Workspace))
	if err != nil {
		return empty, agentflow.RejectedError("skill", err.Error())
	}
	if strings.HasPrefix(req.PreviousMessageID, originPrefix) {
		if err := verifyOriginReturn(ctx, srv, req); err != nil {
			return empty, agentflow.RejectedError("send", err.Error())
		}
		d.stateMu.Lock()
		if prior := d.threads[req.SessionID]; prior != nil && prior.ActiveMsgID == "" {
			delete(d.threads, req.SessionID)
		}
		d.stateMu.Unlock()
	}
	th, err := d.ensureThreadLoaded(ctx, srv, req.SessionID, req.Workspace, skillPath)
	if err != nil {
		return empty, agentflow.RejectedError("send", err.Error())
	}
	d.stateMu.Lock()
	if th.ActiveMsgID != "" {
		d.stateMu.Unlock()
		return empty, agentflow.RejectedError("send", "Codex 会话当前已有在途轮次")
	}
	if req.PreviousIdle != "" && th.LastIdle != "" && th.LastIdle != req.PreviousIdle {
		d.stateMu.Unlock()
		return empty, agentflow.RejectedError("send", "Codex 会话边界已变化，请先核对原生会话")
	}
	currentModel, currentLevel := th.Model, th.ThinkingLevel
	d.stateMu.Unlock()

	var provider, slug, effort string
	if req.KeepModel {
		provider, slug, _ = agentflow.SplitModel(currentModel)
		effort = currentLevel
		if len(req.Images) > 0 {
			if _, _, _, err := d.resolveModelAndEffort(ctx, srv, currentModel, currentLevel, true); err != nil {
				return empty, agentflow.RejectedError("model", err.Error())
			}
		}
	} else {
		targetModel := agentflow.FirstNonEmpty(req.Model, currentModel)
		targetLevel := agentflow.FirstNonEmpty(req.ThinkingLevel, agentflow.DefaultThinkingLevel)
		provider, slug, effort, err = d.resolveModelAndEffort(ctx, srv, targetModel, targetLevel, len(req.Images) > 0)
		if err != nil {
			return empty, agentflow.RejectedError("model", err.Error())
		}
	}
	actualModel := currentModel
	if provider != "" && slug != "" {
		actualModel = provider + "/" + slug
	}
	if effort == "" {
		effort = agentflow.DefaultThinkingLevel
	}

	inputs, err := d.buildTurnInputs(skillPath, req.Prompt, req.Images)
	if err != nil {
		return empty, agentflow.RejectedError("send", err.Error())
	}
	params := map[string]any{
		"threadId":            req.SessionID,
		"cwd":                 filepath.Clean(req.Workspace),
		"clientUserMessageId": req.MessageID,
		"input":               inputs,
	}
	if !req.KeepModel {
		if slug != "" {
			params["model"] = slug
		}
		if effort != "" && effort != agentflow.DefaultThinkingLevel {
			params["effort"] = effort
		}
	}

	if strings.HasPrefix(req.PreviousMessageID, originPrefix) {
		if err := verifyOriginReturn(ctx, srv, req); err != nil {
			return empty, agentflow.RejectedError("send", err.Error())
		}
	}
	turn := &turnState{
		MessageID:     req.MessageID,
		PreviousIdle:  req.PreviousIdle,
		Model:         actualModel,
		ThinkingLevel: effort,
		Prompt:        req.Prompt,
	}
	d.stateMu.Lock()
	th.SkillPath = skillPath
	th.Turns[req.MessageID] = turn
	th.ActiveMsgID = req.MessageID
	d.stateMu.Unlock()

	var resp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	gotResp, err := srv.call(ctx, "turn/start", params, &resp)
	if err != nil {
		if !gotResp {
			return empty, agentflow.UnknownError("send", "Codex 入队结果未确认："+err.Error())
		}
		d.stateMu.Lock()
		defer d.stateMu.Unlock()
		if turn.Delivered {
			return empty, agentflow.UnknownError("send", "Codex 已开始执行但响应异常，请核对原轮次")
		}
		th.ActiveMsgID = ""
		delete(th.Turns, req.MessageID)
		return empty, agentflow.RejectedError("send", "Codex 拒绝任务："+err.Error())
	}
	d.stateMu.Lock()
	turn.Queued = true
	th.Model, th.ThinkingLevel = actualModel, effort
	if resp.Turn.ID != "" && !turn.Ended {
		turn.TurnID = resp.Turn.ID
	}
	d.stateMu.Unlock()
	return agentflow.SendReceipt{
		Queued:        true,
		MessageID:     req.MessageID,
		Model:         actualModel,
		ThinkingLevel: effort,
	}, nil
}

func (d *Driver) buildTurnInputs(skillPath, prompt string, imageIDs []string) ([]map[string]any, error) {
	inputs := make([]map[string]any, 0, len(imageIDs)+2)
	if skillPath != "" {
		inputs = append(inputs, map[string]any{
			"type": "skill",
			"name": skillName,
			"path": skillPath,
		})
	}
	inputs = append(inputs, map[string]any{
		"type": "text",
		"text": prompt,
	})
	for _, imgID := range imageIDs {
		if d.readImage == nil {
			return nil, errors.New("图片存储不可用")
		}
		raw, err := d.readImage(imgID)
		if err != nil {
			return nil, errors.New("读取任务图片失败")
		}
		mime := http.DetectContentType(raw)
		if (mime != "image/png" && mime != "image/jpeg") || len(raw) > agentflow.MaxImageBytes {
			return nil, errors.New("图片格式或大小无效")
		}
		inputs = append(inputs, map[string]any{
			"type": "image",
			"url":  "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw),
		})
	}
	return inputs, nil
}
