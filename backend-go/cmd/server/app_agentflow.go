package main

import (
	"context"
	"fmt"
	"path/filepath"

	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/agentflow/localipc"
	"insistanan/api-proxy/internal/management/agentflow/opencodev2"
)

func (a *app) startAgentFlow(ctx context.Context) error {
	var discovery opencodev2.Discovery
	a.registerCleanup("OpenCode 本机连接", discovery.Close)
	resolve := func(ctx context.Context) (*opencodev2.Driver, error) {
		return discovery.Resolve(ctx, a.openCodeSkillPath, a.agentFlowStore.Image)
	}
	a.agentDrivers = map[string]func(context.Context) (agentflow.AgentDriver, error){
		"opencode": func(ctx context.Context) (agentflow.AgentDriver, error) { return resolve(ctx) },
	}
	gateway, err := localipc.NewGateway(a.agentFlowStore, func(ctx context.Context, binding localipc.Binding) (agentflow.LocalSource, error) {
		var empty agentflow.LocalSource
		if binding.Client != "opencode" {
			return empty, fmt.Errorf("%w: 当前客户端尚未支持原生接入", agentflow.ErrInvalid)
		}
		driver, err := resolve(ctx)
		if err != nil {
			return empty, fmt.Errorf("%w: 无法确认 OpenCode 本机服务，请核对服务状态", agentflow.ErrInvalid)
		}
		input, err := driver.Current(ctx, binding.SessionID, binding.Workspace)
		if err != nil {
			return empty, fmt.Errorf("%w: 无法确认本轮原生输入，请核对当前会话、工作区和编排技能", agentflow.ErrInvalid)
		}
		return agentflow.LocalSource{
			Client: driver.ID(), Scope: driver.Scope(), Workspace: filepath.Clean(input.Workspace),
			SessionID: input.SessionID, MessageID: input.MessageID, PreviousIdle: input.PreviousIdle,
			Model: input.Model, ThinkingLevel: input.ThinkingLevel, Prompt: input.Prompt, SelectedSkill: input.SelectedSkill,
			Capabilities: agentflow.InstalledAgent{ID: driver.ID(), Models: input.Models},
			Images:       input.Images, MissingImages: input.MissingImages,
		}, nil
	})
	if err != nil {
		return err
	}
	stop, err := gateway.Start(ctx, a.resolveAgentDriver, a.checkAgentSkill)
	if err != nil {
		return err
	}
	a.registerWorker("智能体本机通信与调度", stop)
	return nil
}

func (a *app) openCodeSkillPath(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scripts, err := a.skillsAPI.AgentSkillScripts("opencode")
	if err != nil {
		return nil, err
	}
	// 每个启用副本都已核对内置包，实际加载哪个由工作区返回的清单路径决定。
	paths := make([]string, len(scripts))
	for i, script := range scripts {
		paths[i] = filepath.Join(filepath.Dir(filepath.Dir(script)), "SKILL.md")
	}
	return paths, nil
}
