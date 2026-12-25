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

// ModelOptions 按目标工作区读取原生能力，不用全局配置代替项目与内置模型。
func (d *Driver) ModelOptions(ctx context.Context, workspace string) ([]agentflow.AgentModelOption, error) {
	options, err := d.models(ctx, workspace)
	if err != nil {
		return nil, err
	}
	models := make([]agentflow.AgentModelOption, 0, len(options))
	for _, option := range options {
		if !option.Enabled || !option.Capabilities.Tools {
			continue
		}
		model := agentflow.AgentModelOption{ID: option.ProviderID + "/" + option.ID, ThinkingLevels: []string{}}
		for _, variant := range option.Variants {
			model.ThinkingLevels = append(model.ThinkingLevels, variant.ID)
		}
		models = append(models, model)
	}
	return models, nil
}

func (d *Driver) model(ctx context.Context, workspace, name, level string, images bool) (modelRef, error) {
	var options []modelOption
	if name == "" {
		var response struct {
			Location location     `json:"location"`
			Data     *modelOption `json:"data"`
		}
		query := url.Values{"location[directory]": {workspace}}
		if err := d.request(ctx, http.MethodGet, "/api/model/default?"+query.Encode(), nil, &response, 1<<20); err != nil {
			return modelRef{}, err
		}
		if !sameDirectory(workspace, response.Location.Directory) || response.Data == nil || response.Data.ProviderID == "" || response.Data.ID == "" {
			return modelRef{}, errors.New("OpenCode 当前工作区没有可用的默认模型")
		}
		name = response.Data.ProviderID + "/" + response.Data.ID
		options = []modelOption{*response.Data}
	} else {
		var err error
		options, err = d.models(ctx, workspace)
		if err != nil {
			return modelRef{}, err
		}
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
		return empty, agentflow.RejectedError("create", "创建会话的轮次身份无效")
	}
	if _, err := d.loadedSkill(ctx, r.Workspace); err != nil {
		return empty, agentflow.RejectedError("skill", "无法确认工作区已加载启用的编排技能")
	}
	m, err := d.model(ctx, r.Workspace, r.Model, r.ThinkingLevel, false)
	if err != nil {
		return empty, agentflow.RejectedError("model", err.Error())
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
	identity := agentflow.SessionIdentity{SessionID: s.ID, Model: s.Model.name(), ThinkingLevel: s.Model.level()}
	if s.Model.name() != m.name() || (m.Variant != "" && s.Model.level() != m.Variant) {
		return identity, agentflow.RejectedError("model", "OpenCode 新会话配置与解析结果不符，输入未发送")
	}
	return identity, nil
}

func (d *Driver) ready(ctx context.Context, r agentflow.SendRequest) (sessionInfo, error) {
	// 派发顺序由内核保证。原生会话允许人工对话，回答使用 queue 等待送达，
	// 不要求历史最后一条输入仍是上一次网关消息。
	return d.session(ctx, r.SessionID, r.Workspace)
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
		return empty, agentflow.RejectedError("send", "目标输入或任务内容无效")
	}
	files, err := d.files(r.Images)
	if err != nil {
		return empty, agentflow.RejectedError("image", "待发送图片缺失或损坏")
	}
	skillID, err := d.loadedSkill(ctx, r.Workspace)
	if err != nil {
		return empty, agentflow.RejectedError("skill", "无法确认工作区已加载启用的编排技能")
	}
	s, err := d.ready(ctx, r)
	if err != nil {
		return empty, agentflow.RejectedError("session", "原生会话不可用或工作区已变化")
	}
	name, level := r.Model, r.ThinkingLevel
	if r.KeepModel {
		name, level = s.Model.name(), s.Model.level()
	} else if name == "" {
		name = s.Model.name()
	}
	model, err := d.model(ctx, r.Workspace, name, level, len(files) > 0)
	if err != nil {
		return empty, agentflow.RejectedError("model", err.Error())
	}
	path := "/api/session/" + s.ID
	if !r.KeepModel && !s.Model.same(model) {
		if err := d.request(ctx, http.MethodPost, path+"/model", map[string]modelRef{"model": model}, nil, 0); err != nil {
			return empty, agentflow.RejectedError("model", "切换配置结果未确认，任务尚未投递")
		}
		current, err := d.ready(ctx, r)
		if err != nil || !current.Model.same(model) || current.ProjectID != s.ProjectID || current.Time.Created != s.Time.Created {
			return empty, agentflow.RejectedError("model", "切换后未能确认模型、等级或会话边界，任务尚未投递")
		}
	}
	if r.Automatic {
		// 自动恢复等待期间，用户可能已经自行继续。人工继续仍沿用原生排队行为。
		queue, err := d.inbox(ctx, s.ID)
		if err != nil || len(queue) > 0 || active(s) {
			return empty, agentflow.RejectedError("session", "无法确认原生会话空闲，已取消自动继续")
		}
		b, err := d.locate(ctx, s.ID, r.PreviousMessageID)
		if err != nil || b.extra || b.end.ID == "" || b.end.ID != r.PreviousIdle {
			return empty, agentflow.RejectedError("session", "无法确认上轮结束边界，已取消自动继续")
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
	return agentflow.SendReceipt{MessageID: item.ID, Queued: true, Model: model.name(), ThinkingLevel: model.level()}, nil
}
