package opencodev2

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

var _ agentflow.AgentDriver = (*Driver)(nil)

const skillName = "agent-orchestration"

type skill struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type modelOption struct {
	ID           string `json:"id"`
	ProviderID   string `json:"providerID"`
	Enabled      bool   `json:"enabled"`
	Capabilities struct {
		Tools bool     `json:"tools"`
		Input []string `json:"input"`
	} `json:"capabilities"`
	Variants []struct {
		ID string `json:"id"`
	} `json:"variants"`
}

func (d *Driver) loadedSkill(ctx context.Context, workspace string) (string, error) {
	if d.skillPath == nil {
		return "", errors.New("无法核对已启用的编排技能")
	}
	path, err := d.skillPath(ctx)
	if err != nil {
		return "", err
	}
	var response struct {
		Location location `json:"location"`
		Data     []skill  `json:"data"`
	}
	query := url.Values{"location[directory]": {workspace}}
	if err := d.request(ctx, http.MethodGet, "/api/skill?"+query.Encode(), nil, &response, 16<<20); err != nil {
		return "", err
	}
	if !sameDirectory(workspace, response.Location.Directory) {
		return "", errSession
	}
	var id string
	for _, loaded := range response.Data {
		if loaded.Name != skillName {
			continue
		}
		verified := slices.ContainsFunc(path, func(manifest string) bool {
			return sameDirectory(loaded.Path, manifest)
		})
		if id != "" || loaded.ID == "" || !verified {
			return "", errors.New("工作区加载的编排技能与已启用副本不一致")
		}
		id = loaded.ID
	}
	if id == "" {
		return "", errors.New("OpenCode 当前工作区未加载编排技能")
	}
	return id, nil
}

func (d *Driver) models(ctx context.Context, workspace string) ([]modelOption, error) {
	var response struct {
		Location location      `json:"location"`
		Data     []modelOption `json:"data"`
	}
	query := url.Values{"location[directory]": {workspace}}
	if err := d.request(ctx, http.MethodGet, "/api/model?"+query.Encode(), nil, &response, 32<<20); err != nil {
		return nil, err
	}
	if !sameDirectory(workspace, response.Location.Directory) || response.Data == nil {
		return nil, errSession
	}
	return response.Data, nil
}

func (d *Driver) model(ctx context.Context, workspace, name, level string, images bool) (modelRef, error) {
	options, err := d.models(ctx, workspace)
	if err != nil {
		return modelRef{}, err
	}
	for _, option := range options {
		m := modelRef{ID: option.ID, ProviderID: option.ProviderID}
		if m.name() != name || !option.Enabled || !option.Capabilities.Tools {
			continue
		}
		if images && !slices.Contains(option.Capabilities.Input, "image") {
			return modelRef{}, errors.New("指定模型不支持图片输入")
		}
		if level == "default" {
			return m, nil
		}
		for _, variant := range option.Variants {
			if level != "" && variant.ID == level {
				m.Variant = level
				return m, nil
			}
		}
		return modelRef{}, errors.New("指定模型不支持所选思考等级")
	}
	return modelRef{}, errors.New("指定模型不可用或不支持工具调用")
}

func (d *Driver) Create(ctx context.Context, r agentflow.CreateSessionRequest) (agentflow.SessionIdentity, error) {
	var empty agentflow.SessionIdentity
	if r.Client != d.ID() || r.TurnID == "" {
		return empty, rejected("create", "创建会话的轮次身份无效")
	}
	if _, err := d.loadedSkill(ctx, r.Workspace); err != nil {
		return empty, rejected("skill", "无法确认工作区已加载启用的编排技能")
	}
	m, err := d.model(ctx, r.Workspace, r.Model, r.ThinkingLevel, false)
	if err != nil {
		return empty, rejected("model", err.Error())
	}
	var response struct {
		Data sessionInfo `json:"data"`
	}
	body := map[string]any{"title": r.Title, "location": location{r.Workspace}, "model": m}
	if err := d.request(ctx, http.MethodPost, "/api/session", body, &response, 1<<20); err != nil {
		return empty, uncertain("create")
	}
	s := response.Data
	if !s.valid(s.ID, r.Workspace) {
		return empty, uncertain("create")
	}
	// 即使模型不符也交还新会话身份，内核保留创建事实并停止派发。
	return agentflow.SessionIdentity{SessionID: s.ID, Model: s.Model.name(), ThinkingLevel: s.Model.level()}, nil
}

func (d *Driver) ready(ctx context.Context, r agentflow.SendRequest) (sessionInfo, error) {
	s, err := d.session(ctx, r.SessionID, r.Workspace)
	if err != nil {
		return sessionInfo{}, err
	}
	if s.Time.Busy != nil && (s.Time.Idle == nil || *s.Time.Busy > *s.Time.Idle) {
		return sessionInfo{}, errSession
	}
	if r.PreviousMessageID == "" {
		if r.PreviousIdle != "" {
			return sessionInfo{}, errHistory
		}
		err := d.newestFirst(ctx, s.ID, func(m marker) (bool, error) {
			if m.Type != "model-switched" && m.Type != "agent-switched" {
				return false, errHistory
			}
			return false, nil
		})
		if err != nil {
			return sessionInfo{}, err
		}
	} else {
		b, err := d.locate(ctx, s.ID, r.PreviousMessageID)
		if err != nil || b.extra || b.end.ID == "" || b.end.ID != r.PreviousIdle {
			return sessionInfo{}, errHistory
		}
	}
	if waiting, err := d.pending(ctx, s.ID); err != nil || waiting {
		return sessionInfo{}, errSession
	}
	if queue, err := d.inbox(ctx, s.ID); err != nil || len(queue) != 0 {
		return sessionInfo{}, errSession
	}
	return s, nil
}

type fileInput struct {
	URI string `json:"uri"`
}

func (d *Driver) files(ids []string) ([]fileInput, error) {
	files := make([]fileInput, 0, len(ids))
	for _, id := range ids {
		if d.image == nil {
			return nil, errors.New("图片存储不可用")
		}
		data, err := d.image(id)
		if err != nil {
			return nil, err
		}
		mime := http.DetectContentType(data)
		if mime != "image/png" && mime != "image/jpeg" || len(data) > agentflow.MaxImageBytes {
			return nil, errors.New("图片内容无效")
		}
		files = append(files, fileInput{URI: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)})
	}
	return files, nil
}

func (d *Driver) Send(ctx context.Context, r agentflow.SendRequest) (agentflow.SendReceipt, error) {
	var empty agentflow.SendReceipt
	if r.Client != d.ID() || !messageID.MatchString(r.MessageID) || strings.TrimSpace(r.Prompt) == "" {
		return empty, rejected("send", "目标输入或任务内容无效")
	}
	files, err := d.files(r.Images)
	if err != nil {
		return empty, rejected("image", "待发送图片缺失或损坏")
	}
	skillID, err := d.loadedSkill(ctx, r.Workspace)
	if err != nil {
		return empty, rejected("skill", "无法确认工作区已加载启用的编排技能")
	}
	model, err := d.model(ctx, r.Workspace, r.Model, r.ThinkingLevel, len(files) > 0)
	if err != nil {
		return empty, rejected("model", err.Error())
	}
	s, err := d.ready(ctx, r)
	if err != nil {
		return empty, rejected("boundary", "原生会话未就绪或上一轮边界已变化")
	}
	path := "/api/session/" + s.ID
	if !s.Model.same(model) {
		if s.Model.name() != r.Model && !r.AllowModelChange || s.Model.level() != r.ThinkingLevel && !r.AllowThinkingChange {
			return empty, rejected("model", "原生模型或思考等级已变化，请重新确认")
		}
		if err := d.request(ctx, http.MethodPost, path+"/model", map[string]modelRef{"model": model}, nil, 0); err != nil {
			return empty, rejected("model", "切换配置结果未确认，任务尚未投递")
		}
		current, err := d.ready(ctx, r)
		if err != nil || !current.Model.same(model) || current.ProjectID != s.ProjectID || current.Time.Created != s.Time.Created {
			return empty, rejected("model", "切换后未能确认模型、等级或会话边界，任务尚未投递")
		}
	}
	body := map[string]any{"id": r.MessageID, "text": r.Prompt, "delivery": "queue", "resume": true,
		"files": files, "skills": []map[string]string{{"id": skillID}}}
	var response struct {
		Data inboxItem `json:"data"`
	}
	if err := d.request(ctx, http.MethodPost, path+"/prompt", body, &response, 128<<20); err != nil {
		return empty, uncertain("prompt")
	}
	item := response.Data
	if item.ID != r.MessageID || item.SessionID != s.ID || item.Type != "user" || item.Delivery != "queue" {
		return empty, uncertain("prompt")
	}
	return agentflow.SendReceipt{MessageID: item.ID, Queued: true}, nil
}
