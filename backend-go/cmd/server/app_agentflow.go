package main

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/agentflow/claudesdk"
	"insistanan/api-proxy/internal/management/agentflow/codexrpc"
	"insistanan/api-proxy/internal/management/agentflow/localipc"
	"insistanan/api-proxy/internal/management/agentflow/opencodev2"
	"insistanan/api-proxy/internal/management/agentflow/pirpc"
)

// 直接交付的客户端使用原生响应，不注册脚本回连入口。
func (a *app) registerNativeDeliveryDrivers() {
	home, err := agentpaths.Root("dsh")
	var dsh *agentflow.DSHDriver
	if err == nil {
		dsh, err = agentflow.NewDSHDriver(home)
	}
	if dsh != nil {
		a.registerCleanup("DSH ACP", dsh.Close)
	}
	a.management.agentDrivers["dsh"] = func(context.Context) (agentflow.AgentDriver, error) { return dsh, err }

	// 首次探测失败不缓存，允许安装或修复客户端后重新检测。
	var mu sync.Mutex
	var roam *agentflow.PiRoamDriver
	a.management.agentDrivers["pi-roam"] = func(ctx context.Context) (agentflow.AgentDriver, error) {
		mu.Lock()
		defer mu.Unlock()
		if roam == nil {
			call, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			driver, initErr := agentflow.NewPiRoamDriver(call)
			if initErr != nil {
				return nil, initErr
			}
			roam = driver
		}
		return roam, nil
	}
}

func (a *app) startAgentFlow(ctx context.Context) error {
	a.management.agentFlowStore.SetHistoryPolicy(func() bool { return a.infra.cfgManager.GetOfficialSkillsSettings().AgentFlow.ShareHistory })
	var discovery opencodev2.Discovery
	a.registerCleanup("OpenCode 本机连接", discovery.Close)
	resolveOpenCode := func(ctx context.Context) (*opencodev2.Driver, error) {
		return discovery.Resolve(ctx, a.skillPathsFor("opencode"), a.management.agentFlowStore.Image)
	}

	var piDriver *pirpc.Driver
	piDir, piInitErr := piagent.ResolveConfigDir()
	if piInitErr == nil {
		piDriver, piInitErr = pirpc.New(piDir, a.piSkillDirs, a.management.agentFlowStore.Image)
	}
	if piDriver != nil {
		a.registerCleanup("Pi 受管会话", piDriver.Close)
	}
	resolvePi := func(_ context.Context) (*pirpc.Driver, error) {
		if piDriver == nil {
			if piInitErr != nil {
				return nil, piInitErr
			}
			return nil, fmt.Errorf("未检测到本机 pi 命令，请先安装 Pi CLI")
		}
		return piDriver, nil
	}

	var codexDriver *codexrpc.Driver
	codexDir, codexInitErr := agentpaths.Root("codex")
	if codexInitErr == nil {
		codexDriver, codexInitErr = codexrpc.New(codexDir, a.skillPathsFor("codex"), a.management.agentFlowStore.Image)
	}
	if codexDriver != nil {
		a.registerCleanup("Codex 受管会话", codexDriver.Close)
	}
	resolveCodex := func(_ context.Context) (*codexrpc.Driver, error) {
		if codexDriver == nil {
			if codexInitErr != nil {
				return nil, codexInitErr
			}
			return nil, fmt.Errorf("未检测到本机 codex 命令，请先安装 Codex CLI")
		}
		return codexDriver, nil
	}

	var claudeDriver *claudesdk.Driver
	claudeDir, claudeInitErr := agentpaths.Root("claude")
	if claudeInitErr == nil {
		claudeDriver, claudeInitErr = claudesdk.New(claudeDir, a.skillPathsFor("claude"), a.management.agentFlowStore.Image, a.management.agentFlowStore.HandleLocal)
	}
	if claudeDriver != nil {
		a.registerCleanup("Claude Code 受管会话", claudeDriver.Close)
	}
	resolveClaude := func(_ context.Context) (*claudesdk.Driver, error) {
		if claudeDriver == nil {
			if claudeInitErr != nil {
				return nil, claudeInitErr
			}
			return nil, fmt.Errorf("未检测到本机 claude 命令，请先安装 Claude Code CLI")
		}
		return claudeDriver, nil
	}

	a.management.agentDrivers = map[string]func(context.Context) (agentflow.AgentDriver, error){
		"opencode": func(ctx context.Context) (agentflow.AgentDriver, error) { return resolveOpenCode(ctx) },
		"pi":       func(ctx context.Context) (agentflow.AgentDriver, error) { return resolvePi(ctx) },
		"codex":    func(ctx context.Context) (agentflow.AgentDriver, error) { return resolveCodex(ctx) },
		"claude":   func(ctx context.Context) (agentflow.AgentDriver, error) { return resolveClaude(ctx) },
	}
	a.registerNativeDeliveryDrivers()
	gateway, err := localipc.NewGateway(a.management.agentFlowStore, func(ctx context.Context, binding localipc.Binding) (agentflow.LocalSource, error) {
		var empty agentflow.LocalSource
		load := func(ctx context.Context, client string, models bool) (agentflow.InstalledAgent, error) {
			if !models {
				if _, err := a.resolveAgentDriver(ctx, client); err != nil {
					return agentflow.InstalledAgent{}, err
				}
				return agentflow.InstalledAgent{ID: client, Installed: true, Managed: true}, nil
			}
			if client == "opencode" {
				driver, err := resolveOpenCode(ctx)
				if err != nil {
					return agentflow.InstalledAgent{}, err
				}
				models, err := driver.ModelOptions(ctx, binding.Workspace)
				return agentflow.InstalledAgent{ID: client, Installed: true, Managed: true, Models: models}, err
			}
			return a.installedAgent(ctx, clients.InstalledAgentCatalog(ctx, client, a.clients.piAgentAPI, false)), nil
		}
		switch binding.Client {
		case "opencode":
			driver, err := resolveOpenCode(ctx)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 OpenCode 本机服务，请核对服务状态", agentflow.ErrInvalid)
			}
			input, err := driver.Current(ctx, binding.SessionID, binding.Workspace)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认本轮原生输入，请核对当前会话、工作区和编排技能", agentflow.ErrInvalid)
			}
			ocCap := agentflow.InstalledAgent{ID: driver.ID(), Installed: true, Managed: true}
			policy := a.infra.cfgManager.GetOfficialSkillsSettings().AgentFlow
			return agentflow.LocalSource{
				Client: driver.ID(), Scope: driver.Scope(), Workspace: filepath.Clean(input.Workspace),
				SessionID: input.SessionID, MessageID: input.MessageID, PreviousIdle: input.PreviousIdle,
				Model: input.Model, ThinkingLevel: input.ThinkingLevel, Prompt: input.Prompt, SelectedSkill: input.SelectedSkill,
				Policy: agentflow.RelayPolicy(policy), Capabilities: ocCap, LoadCapabilities: load,
				Images: input.Images, MissingImages: input.MissingImages,
			}, nil
		case "pi":
			driver, err := resolvePi(ctx)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 Pi 受管会话", agentflow.ErrInvalid)
			}
			src, err := driver.Current(ctx, binding.SessionID, binding.Workspace)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 Pi 受管轮次：%v", agentflow.ErrInvalid, err)
			}
			src.Capabilities = agentflow.InstalledAgent{ID: "pi", Installed: true, Managed: true}
			src.LoadCapabilities = load
			return src, nil
		case "codex":
			driver, err := resolveCodex(ctx)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 Codex 受管会话", agentflow.ErrInvalid)
			}
			src, err := driver.Current(ctx, binding.SessionID, binding.Workspace)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 Codex 轮次：%v", agentflow.ErrInvalid, err)
			}
			src.Capabilities = agentflow.InstalledAgent{ID: "codex", Installed: true, Managed: true}
			src.LoadCapabilities = load
			return src, nil
		case "claude":
			driver, err := resolveClaude(ctx)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 Claude Code 受管会话", agentflow.ErrInvalid)
			}
			src, err := driver.Current(ctx, binding.SessionID, binding.Workspace)
			if err != nil {
				return empty, fmt.Errorf("%w: 无法确认 Claude Code 受管轮次：%v", agentflow.ErrInvalid, err)
			}
			src.Capabilities = agentflow.InstalledAgent{ID: "claude", Installed: true, Managed: true}
			src.LoadCapabilities = load
			return src, nil
		default:
			return empty, fmt.Errorf("%w: 当前客户端尚未支持原生接入", agentflow.ErrInvalid)
		}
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

func (a *app) skillPathsFor(client string) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		scripts, err := a.clients.skillsAPI.AgentSkillScripts(client)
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
}

func (a *app) piSkillDirs(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scripts, err := a.clients.skillsAPI.AgentSkillScripts("pi")
	if err != nil {
		return nil, err
	}
	dirs := make([]string, len(scripts))
	for i, script := range scripts {
		dirs[i] = filepath.Dir(filepath.Dir(script))
	}
	return dirs, nil
}
