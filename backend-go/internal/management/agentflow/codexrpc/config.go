package codexrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/management/agentflow"
)

type modelEntry struct {
	ID                        string   `json:"id"`
	Model                     string   `json:"model"`
	DisplayName               string   `json:"displayName"`
	IsDefault                 bool     `json:"isDefault"`
	DefaultReasoningEffort    string   `json:"defaultReasoningEffort"`
	InputModalities           []string `json:"inputModalities"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

func (d *Driver) listModels(ctx context.Context, srv *appServer) ([]modelEntry, error) {
	var all []modelEntry
	var cursor string
	for range 16 {
		params := map[string]any{"limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var resp struct {
			Data       []modelEntry `json:"data"`
			NextCursor string       `json:"nextCursor"`
		}
		if _, err := srv.call(ctx, "model/list", params, &resp); err != nil {
			return nil, fmt.Errorf("读取 Codex 模型列表失败：%w", err)
		}
		all = append(all, resp.Data...)
		if resp.NextCursor == "" || len(resp.Data) == 0 {
			break
		}
		cursor = resp.NextCursor
	}
	return all, nil
}

func (d *Driver) readDefaultConfig(ctx context.Context, srv *appServer) (provider, model, effort string, providers map[string]bool, err error) {
	var resp struct {
		Config struct {
			Model           string         `json:"model"`
			ModelProvider   string         `json:"model_provider"`
			ReasoningEffort string         `json:"model_reasoning_effort"`
			ModelProviders  map[string]any `json:"model_providers"`
		} `json:"config"`
	}
	if _, err := srv.call(ctx, "config/read", map[string]any{}, &resp); err != nil {
		return "", "", "", nil, fmt.Errorf("读取 Codex 配置失败：%w", err)
	}
	provider = strings.TrimSpace(resp.Config.ModelProvider)
	if provider == "" {
		provider = "openai"
	}
	providers = map[string]bool{provider: true}
	for k := range resp.Config.ModelProviders {
		if id := strings.TrimSpace(k); id != "" {
			providers[id] = true
		}
	}
	return provider, strings.TrimSpace(resp.Config.Model), strings.TrimSpace(resp.Config.ReasoningEffort), providers, nil
}

// ModelOptions 返回 Codex 运行时探测到的完整模型目录（provider/slug 格式）。
func (d *Driver) ModelOptions(ctx context.Context) ([]agentflow.AgentModelOption, error) {
	srv, err := d.ensureServer(ctx)
	if err != nil {
		return nil, err
	}
	provider, _, _, _, err := d.readDefaultConfig(ctx, srv)
	if err != nil {
		return nil, err
	}
	entries, err := d.listModels(ctx, srv)
	if err != nil {
		return nil, err
	}
	options := make([]agentflow.AgentModelOption, 0, len(entries))
	for _, entry := range entries {
		slug := agentflow.FirstNonEmpty(entry.Model, entry.ID)
		if slug == "" {
			continue
		}
		levels := make([]string, 0, len(entry.SupportedReasoningEfforts))
		for _, opt := range entry.SupportedReasoningEfforts {
			if effort := strings.TrimSpace(opt.ReasoningEffort); effort != "" {
				levels = append(levels, effort)
			}
		}
		name := agentflow.FirstNonEmpty(entry.DisplayName, provider+"/"+slug)
		options = append(options, agentflow.AgentModelOption{
			ID:             provider + "/" + slug,
			Name:           name,
			ThinkingLevels: levels,
		})
	}
	return options, nil
}

func (d *Driver) resolveModelAndEffort(ctx context.Context, srv *appServer, requestedModel, requestedLevel string, needImage bool) (provider, slug, effort string, err error) {
	defaultProvider, defaultModel, defaultEffort, providers, err := d.readDefaultConfig(ctx, srv)
	if err != nil {
		return "", "", "", err
	}
	entries, err := d.listModels(ctx, srv)
	if err != nil {
		return "", "", "", err
	}
	provider = defaultProvider
	slug = defaultModel
	if strings.TrimSpace(requestedModel) != "" {
		reqProvider, reqSlug, ok := agentflow.SplitModel(requestedModel)
		if !ok {
			return "", "", "", errors.New("Codex 模型须使用 provider/model 格式")
		}
		if !providers[reqProvider] {
			return "", "", "", fmt.Errorf("Codex 未配置提供商 %s", reqProvider)
		}
		provider = reqProvider
		slug = reqSlug
	}
	var matched *modelEntry
	for i := range entries {
		entry := &entries[i]
		if slug == "" && entry.IsDefault {
			matched = entry
			slug = agentflow.FirstNonEmpty(entry.Model, entry.ID)
			break
		}
		if slug != "" && (entry.Model == slug || entry.ID == slug) {
			matched = entry
			slug = agentflow.FirstNonEmpty(entry.Model, entry.ID)
			break
		}
	}
	if matched == nil || slug == "" {
		return "", "", "", fmt.Errorf("Codex 不支持模型 %s/%s", provider, slug)
	}
	if needImage && len(matched.InputModalities) > 0 && !slices.Contains(matched.InputModalities, "image") {
		return "", "", "", fmt.Errorf("Codex 模型 %s/%s 不支持图片输入", provider, slug)
	}
	supported := make([]string, 0, len(matched.SupportedReasoningEfforts))
	for _, opt := range matched.SupportedReasoningEfforts {
		if e := strings.TrimSpace(opt.ReasoningEffort); e != "" {
			supported = append(supported, e)
		}
	}
	level := strings.TrimSpace(requestedLevel)
	if level == "" || level == agentflow.DefaultThinkingLevel {
		return provider, slug, agentflow.FirstNonEmpty(defaultEffort, matched.DefaultReasoningEffort), nil
	}
	if len(supported) > 0 && !slices.Contains(supported, level) {
		return "", "", "", fmt.Errorf("Codex 模型 %s/%s 不支持思考等级 %s，可用等级：%v", provider, slug, level, supported)
	}
	return provider, slug, level, nil
}

func (d *Driver) loadedSkill(ctx context.Context, srv *appServer, workspace string) (string, error) {
	if d.skillPaths == nil {
		return "", nil
	}
	allowed, err := d.skillPaths(ctx)
	if err != nil {
		return "", err
	}
	if len(allowed) == 0 {
		return "", errors.New("未启用 Codex 编排 Skill")
	}
	var resp struct {
		Data []struct {
			Skills []struct {
				Name    string `json:"name"`
				Path    string `json:"path"`
				Enabled bool   `json:"enabled"`
			} `json:"skills"`
		} `json:"data"`
	}
	if _, err := srv.call(ctx, "skills/list", map[string]any{"cwds": []string{workspace}}, &resp); err != nil {
		return "", fmt.Errorf("核对 Codex 工作区 Skill 失败：%w", err)
	}
	for _, group := range resp.Data {
		for _, sk := range group.Skills {
			if sk.Name != skillName || !sk.Enabled {
				continue
			}
			for _, candidate := range allowed {
				if agentflow.SameWorkspace(sk.Path, candidate) {
					return sk.Path, nil
				}
			}
		}
	}
	return "", errors.New("Codex 当前工作区未加载已启用的编排 Skill")
}

// handleServerRequest 默认拒绝未由用户授权的交互式服务端请求；
// 仅对命中严格白名单的当前受管会话内置 flow.py 调用返回 accept。
func (d *Driver) handleServerRequest(id json.RawMessage, method string, params json.RawMessage) {
	d.srvMu.Lock()
	srv := d.server
	d.srvMu.Unlock()
	if srv == nil {
		return
	}
	accepted := method == "item/commandExecution/requestApproval" && d.isTrustedFlowApproval(params)
	if !accepted {
		d.noteDeniedRequest(params)
	}
	var err error
	switch method {
	case "item/commandExecution/requestApproval":
		decision := "decline"
		if accepted {
			decision = "accept"
		}
		err = srv.reply(id, map[string]any{"decision": decision}, nil)
	case "item/fileChange/requestApproval":
		err = srv.reply(id, map[string]any{"decision": "decline"}, nil)
	case "mcpServer/elicitation/request":
		err = srv.reply(id, map[string]any{"action": "decline"}, nil)
	case "item/tool/requestUserInput":
		err = srv.reply(id, map[string]any{"answers": map[string]any{}}, nil)
	case "item/permissions/requestApproval":
		err = srv.reply(id, map[string]any{"permissions": map[string]any{}}, nil)
	default:
		err = srv.reply(id, nil, &rpcError{Code: -32601, Message: "受管编排驱动不支持自动授权请求：" + method})
	}
	if err != nil {
		log.Printf("[AgentFlow][CodexRPC] 回复服务端请求 %s 失败: %v", method, err)
	}
}
