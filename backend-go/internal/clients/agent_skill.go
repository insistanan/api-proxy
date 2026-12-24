package clients

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/clients/builtinskills"
	"insistanan/api-proxy/internal/clients/skills"
)

// AgentSkillScripts 只返回已启用、与当前内置包一致的脚本，优先使用客户端专属副本。
func (s *SkillsAPI) AgentSkillScripts(client string) ([]string, error) {
	if client == "opencode" {
		version, reason := probeCachedLocalToolVersion(client, toolSpecs[client], false)
		if reason != "" {
			return nil, errors.New(reason)
		}
		if !strings.HasPrefix(version, "2.") {
			return nil, errors.New("请安装支持受管会话的 OpenCode 2.x")
		}
	}
	return s.enabledAgentScripts(client)
}

func skillLocationKeyForClient(client string) string {
	if client == "claude" {
		return "claude-code"
	}
	return client
}

func (s *SkillsAPI) enabledAgentScripts(client string) ([]string, error) {
	const name = "agent-orchestration"
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, locations, err := s.managedLocations()
	if err != nil {
		return nil, err
	}
	key := skillLocationKeyForClient(client)
	if !skills.IsManagedAgentKey(key) {
		return nil, errors.New("暂不支持此客户端的 Skill 目录")
	}
	manifest, err := skills.ReadManifest(opts.ProjectDir)
	if err != nil {
		return nil, err
	}
	idx := slices.IndexFunc(builtinskills.Catalog, func(p builtinskills.Package) bool { return p.ID == name })
	if idx < 0 {
		return nil, errors.New("未找到智能体编排内置包")
	}
	pkg := builtinskills.Catalog[idx]
	state, err := skills.InspectBuiltin(opts, name, pkg.Version)
	if err != nil {
		return nil, err
	}
	switch {
	case state.Conflict:
		return nil, errors.New("请先处理编排 Skill 冲突")
	case state.Installed == "":
		return nil, errors.New("请安装内置 Skill「智能体编排」")
	case state.Installed != pkg.Version:
		return nil, fmt.Errorf("请将编排 Skill 更新至 %s", pkg.Version)
	}
	enabled := manifest.Skills[name]
	keys := []string{key}
	if (client == "opencode" || client == "codex") && slices.Contains(enabled, "agents") {
		if slices.Contains(state.ExistingTargets, key) && !slices.Contains(enabled, key) {
			return nil, fmt.Errorf("%s 同名副本覆盖了通用 Skill，请先核对并启用该副本", locations[key].Agent)
		}
		keys = append(keys, "agents")
	}
	files, err := pkg.Files()
	if err != nil {
		return nil, err
	}
	var scripts []string
	for _, target := range keys {
		if !slices.Contains(enabled, target) || !slices.Contains(state.ExistingTargets, target) {
			continue
		}
		loc := locations[target]
		script, err := verifyAgentScript(loc.Path, name, state.Revision, files)
		if err != nil {
			return nil, fmt.Errorf("%s：%w", loc.Agent, err)
		}
		scripts = append(scripts, script)
	}
	if len(scripts) == 0 {
		if slices.Contains(enabled, key) || ((client == "opencode" || client == "codex") && slices.Contains(enabled, "agents")) {
			return nil, errors.New("编排 Skill 副本缺失，请重新同步")
		}
		return nil, errors.New("请在 SKILLS 启用通用或客户端专属的智能体编排 Skill")
	}
	return scripts, nil
}

func verifyAgentScript(dir, name, revision string, files map[string][]byte) (string, error) {
	actual, err := skills.ProjectRevision(dir, name)
	if err != nil {
		return "", err
	}
	if actual != revision {
		return "", errors.New("编排 Skill 与项目版本不一致，请重新同步")
	}
	root := filepath.Join(dir, name)
	for path, want := range files {
		got, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return "", fmt.Errorf("读取编排 Skill 失败：%w", err)
		}
		if !bytes.Equal(got, want) {
			return "", errors.New("编排 Skill 已修改，请重新同步")
		}
	}
	return filepath.Abs(filepath.Join(root, "scripts", "flow.py"))
}
