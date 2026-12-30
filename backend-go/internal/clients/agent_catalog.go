package clients

import (
	"context"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/clients/piagent"
)

// AgentModelCatalogEntry 描述某个客户端配置里提取出的可选模型。
type AgentModelCatalogEntry struct {
	ID             string
	Name           string
	ThinkingLevels []string
}

// AgentCatalogEntry 描述本机探测到的一个智能体客户端的安装与模型能力快照。
type AgentCatalogEntry struct {
	ID                   string
	DisplayName          string
	Installed            bool
	Version              string
	VersionError         string
	ConfigError          string
	DefaultModel         string
	DefaultThinkingLevel string
	ThinkingLevels       []string
	Models               []AgentModelCatalogEntry
}

var (
	orchestrationAgentOrder = []string{"opencode", "codex", "claude", "pi", "dsh", "pi-roam"}
	defaultThinkingLevels   = []string{"low", "medium", "high"}
	extendedThinkingLevels  = []string{"minimal", "low", "medium", "high", "xhigh"}
)

// ListInstalledAgentCatalog 并发探测六类受支持客户端的本机安装状态、模型清单与思考等级选项。
// 仅探测本机 CLI 版本（不发 npm 网络请求），单个客户端配置读取失败不会阻断其余客户端探测。
func ListInstalledAgentCatalog(ctx context.Context, piAgentAPI *PiAgentAPI, force bool) []AgentCatalogEntry {
	entries := make([]AgentCatalogEntry, len(orchestrationAgentOrder))
	var wg sync.WaitGroup
	for i, id := range orchestrationAgentOrder {
		wg.Add(1)
		go func(idx int, toolID string) {
			defer wg.Done()
			entries[idx] = InstalledAgentCatalog(ctx, toolID, piAgentAPI, force)
		}(i, id)
	}
	wg.Wait()
	return entries
}

// InstalledAgentCatalog 只读取指定客户端，供原生接入按需加载能力。
func InstalledAgentCatalog(ctx context.Context, id string, piAgentAPI *PiAgentAPI, force bool) AgentCatalogEntry {
	if !slices.Contains(orchestrationAgentOrder, id) {
		return AgentCatalogEntry{ID: id, ConfigError: "不支持的智能体客户端"}
	}
	if id == "pi-roam" {
		_, err := exec.LookPath("pi-roam")
		return AgentCatalogEntry{ID: id, DisplayName: "Pi Roam", Installed: err == nil, DefaultThinkingLevel: "default", Models: []AgentModelCatalogEntry{}, ThinkingLevels: []string{}}
	}
	spec := toolSpecs[id]
	entry := AgentCatalogEntry{ID: id, DisplayName: spec.displayName, DefaultThinkingLevel: "default",
		ThinkingLevels: append([]string(nil), defaultThinkingLevels...), Models: []AgentModelCatalogEntry{}}
	version, reason := probeCachedLocalToolVersion(id, spec, force)
	entry.Version, entry.VersionError = strings.TrimSpace(version), strings.TrimSpace(reason)
	entry.Installed = entry.Version != ""
	if entry.Installed {
		populateAgentModels(ctx, id, piAgentAPI, &entry)
	}
	return entry
}

// probeCachedLocalToolVersion 复用 toolVersionState 缓存仅探测本机版本，避免触发外部 npm 请求。
func probeCachedLocalToolVersion(tool string, spec toolSpec, force bool) (string, string) {
	state := getToolVersionState(tool)
	state.mu.Lock()
	defer state.mu.Unlock()

	ttl := toolVersionCacheTTL
	if state.result.CurrentError != "" {
		ttl = toolVersionFailureCacheTTL
	}
	if !force && !state.currentAt.IsZero() && time.Since(state.currentAt) < ttl {
		return state.result.Current, state.result.CurrentError
	}
	command := spec.command
	if command == "" {
		command = tool
	}
	cur, curErr := toolVersionProbeLocal(context.Background(), command)
	state.result.Tool = tool
	state.result.DisplayName = spec.displayName
	state.result.Current = cur
	state.result.CurrentError = curErr
	state.currentAt = time.Now()
	return cur, curErr
}

func populateAgentModels(ctx context.Context, id string, piAgentAPI *PiAgentAPI, entry *AgentCatalogEntry) {
	switch id {
	case "opencode":
		populateOpenCodeModels(entry)
	case "codex":
		populateCodexModels(ctx, entry)
	case "claude":
		populateClaudeCodeModels(entry)
	case "pi":
		populatePiAgentModels(piAgentAPI, entry)
	case "dsh":
		populateDSHModels(entry)
	}
}

func populateOpenCodeModels(entry *AgentCatalogEntry) {
	cfg, err := GetOpenCodeConfig()
	if err != nil {
		entry.ConfigError = err.Error()
		return
	}
	entry.DefaultModel, _, _ = strings.Cut(strings.TrimSpace(cfg.Model), "#")
	entry.ThinkingLevels = append([]string(nil), extendedThinkingLevels...)
	seen := make(map[string]bool)
	for _, provider := range cfg.Providers {
		for _, model := range provider.Models {
			modelID := strings.TrimSpace(model.Key)
			if modelID == "" {
				continue
			}
			fullID := modelID
			if strings.TrimSpace(provider.ID) != "" && !strings.HasPrefix(modelID, provider.ID+"/") {
				fullID = provider.ID + "/" + modelID
			}
			if seen[fullID] {
				continue
			}
			seen[fullID] = true
			levels := collectOpenCodeThinkingLevels(model)
			name := strings.TrimSpace(model.Name)
			if name == "" {
				name = fullID
			}
			entry.Models = append(entry.Models, AgentModelCatalogEntry{
				ID:             fullID,
				Name:           name,
				ThinkingLevels: levels,
			})
		}
	}
	if entry.DefaultModel != "" && !seen[entry.DefaultModel] {
		entry.Models = append([]AgentModelCatalogEntry{{ID: entry.DefaultModel, Name: entry.DefaultModel}}, entry.Models...)
	}
}

func collectOpenCodeThinkingLevels(model OpenCodeModelView) []string {
	set := make(map[string]bool)
	if effort := strings.TrimSpace(model.DefaultReasoningEffort); effort != "" {
		set[effort] = true
	}
	for id := range model.Variants {
		if name := strings.TrimSpace(id); name != "" {
			set[name] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(set))
}

func populateCodexModels(ctx context.Context, entry *AgentCatalogEntry) {
	cfg, err := GetCodexSettings(ctx)
	if err != nil {
		entry.ConfigError = err.Error()
		return
	}
	provider := strings.TrimSpace(cfg.ActiveProvider)
	if provider == "" {
		provider = strings.TrimSpace(cfg.SelectedProvider)
	}
	if provider == "" {
		provider = "openai"
	}
	qualify := func(slug string) string {
		slug = strings.TrimSpace(slug)
		if slug == "" || strings.Contains(slug, "/") {
			return slug
		}
		return provider + "/" + slug
	}
	entry.DefaultModel = qualify(cfg.Model)
	entry.ThinkingLevels = []string{"low", "medium", "high", "xhigh"}
	if effort := strings.TrimSpace(cfg.ModelReasoningEffort); effort != "" {
		entry.DefaultThinkingLevel = effort
	}
	seen := make(map[string]bool)
	addModels := func(items []CodexModelView) {
		for _, item := range items {
			slug := strings.TrimSpace(item.Slug)
			if slug == "" {
				continue
			}
			fullID := qualify(slug)
			if seen[fullID] {
				continue
			}
			seen[fullID] = true
			name := strings.TrimSpace(item.DisplayName)
			if name == "" {
				name = fullID
			}
			var levels []string
			if len(item.ReasoningLevels) > 0 {
				levels = make([]string, 0, len(item.ReasoningLevels))
				for _, lvl := range item.ReasoningLevels {
					if effort := strings.TrimSpace(lvl); effort != "" {
						levels = append(levels, effort)
					}
				}
			}
			entry.Models = append(entry.Models, AgentModelCatalogEntry{
				ID:             fullID,
				Name:           name,
				ThinkingLevels: levels,
			})
		}
	}
	addModels(cfg.CatalogModels)
	addModels(cfg.BuiltinModels)
	if entry.DefaultModel != "" && !seen[entry.DefaultModel] {
		entry.Models = append([]AgentModelCatalogEntry{{ID: entry.DefaultModel, Name: entry.DefaultModel}}, entry.Models...)
	}
}

func populateClaudeCodeModels(entry *AgentCatalogEntry) {
	cfg, err := GetClaudeCodeSettings()
	if err != nil {
		entry.ConfigError = err.Error()
		return
	}
	entry.ThinkingLevels = []string{"low", "medium", "high", "xhigh", "max"}
	qualify := func(modelID string) string {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" || strings.Contains(modelID, "/") {
			return modelID
		}
		return "anthropic/" + modelID
	}
	seen := make(map[string]bool)
	for _, item := range cfg.ModelDefaults {
		rawModel := strings.TrimSpace(item.Model)
		if rawModel == "" {
			continue
		}
		if item.Supports1M && !strings.HasSuffix(rawModel, claudeCode1MSuffix) {
			rawModel += claudeCode1MSuffix
		}
		fullID := qualify(rawModel)
		if seen[fullID] {
			continue
		}
		seen[fullID] = true
		if entry.DefaultModel == "" {
			entry.DefaultModel = fullID
		}
		label := fullID
		if strings.TrimSpace(item.Family) != "" {
			label = item.Family + " · " + rawModel
		}
		entry.Models = append(entry.Models, AgentModelCatalogEntry{
			ID:   fullID,
			Name: label,
		})
	}
}

func populatePiAgentModels(piAgentAPI *PiAgentAPI, entry *AgentCatalogEntry) {
	entry.ThinkingLevels = slices.Clone(piagent.ThinkingLevels)
	if piAgentAPI == nil {
		return
	}
	piAgentAPI.mu.Lock()
	defer piAgentAPI.mu.Unlock()

	settings, _, _, _, settingsErr := piAgentAPI.store.ReadModelSettings()
	if settingsErr != nil {
		entry.ConfigError = settingsErr.Error()
	} else {
		if strings.TrimSpace(settings.DefaultThinkingLevel) != "" {
			entry.DefaultThinkingLevel = strings.TrimSpace(settings.DefaultThinkingLevel)
		}
		if strings.TrimSpace(settings.DefaultModel) != "" {
			if strings.TrimSpace(settings.DefaultProvider) != "" && !strings.Contains(settings.DefaultModel, "/") {
				entry.DefaultModel = strings.TrimSpace(settings.DefaultProvider) + "/" + strings.TrimSpace(settings.DefaultModel)
			} else {
				entry.DefaultModel = strings.TrimSpace(settings.DefaultModel)
			}
		}
	}

	providers, _, _, _, provErr := piAgentAPI.store.ReadProviders()
	if provErr != nil {
		if entry.ConfigError == "" {
			entry.ConfigError = provErr.Error()
		}
		return
	}
	seen := make(map[string]bool)
	for _, providerID := range slices.Sorted(maps.Keys(providers)) {
		provider := providers[providerID]
		for _, model := range provider.Models {
			modelID := strings.TrimSpace(model.ID)
			if modelID == "" {
				continue
			}
			fullID := providerID + "/" + modelID
			if seen[fullID] {
				continue
			}
			seen[fullID] = true
			name := strings.TrimSpace(model.Name)
			if name == "" {
				name = fullID
			}
			levels, err := piagent.ConfiguredThinkingLevels(model, provider.ModelOverrides[modelID])
			if err != nil {
				entry.ConfigError = err.Error()
				return
			}
			entry.Models = append(entry.Models, AgentModelCatalogEntry{ID: fullID, Name: name, ThinkingLevels: levels})
		}
		// 仅覆盖内置模型时没有基础能力声明，交给驱动读取 Pi 的最终模型。
		for _, modelID := range slices.Sorted(maps.Keys(provider.ModelOverrides)) {
			id := providerID + "/" + modelID
			if !seen[id] {
				seen[id] = true
				entry.Models = append(entry.Models, AgentModelCatalogEntry{ID: id, Name: id})
			}
		}
	}
	for _, enabled := range settings.EnabledModels {
		id := strings.TrimSpace(enabled)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		entry.Models = append(entry.Models, AgentModelCatalogEntry{ID: id, Name: id})
	}
	if entry.DefaultModel != "" && !seen[entry.DefaultModel] {
		entry.Models = append([]AgentModelCatalogEntry{{ID: entry.DefaultModel, Name: entry.DefaultModel}}, entry.Models...)
	}
}

func populateDSHModels(entry *AgentCatalogEntry) {
	cfg, err := GetDSHSettings()
	if err != nil {
		entry.ConfigError = err.Error()
		return
	}
	entry.ThinkingLevels = append([]string(nil), extendedThinkingLevels...)
	if cfg.DefaultModel != nil && strings.TrimSpace(cfg.DefaultModel.Model) != "" {
		if strings.TrimSpace(cfg.DefaultModel.Provider) != "" {
			entry.DefaultModel = strings.TrimSpace(cfg.DefaultModel.Provider) + "/" + strings.TrimSpace(cfg.DefaultModel.Model)
		} else {
			entry.DefaultModel = strings.TrimSpace(cfg.DefaultModel.Model)
		}
	}
	keys := cfg.ProviderKeys
	if len(keys) == 0 {
		keys = slices.Sorted(maps.Keys(cfg.Providers))
	}
	seen := make(map[string]bool)
	for _, key := range keys {
		provider, ok := cfg.Providers[key]
		if !ok {
			continue
		}
		for _, model := range provider.Models {
			modelID := strings.TrimSpace(model.ID)
			if modelID == "" {
				continue
			}
			fullID := key + "/" + modelID
			if seen[fullID] {
				continue
			}
			seen[fullID] = true
			name := strings.TrimSpace(model.Name)
			if name == "" {
				name = fullID
			}
			entry.Models = append(entry.Models, AgentModelCatalogEntry{
				ID:             fullID,
				Name:           name,
				ThinkingLevels: extractDSHThinkingLevels(model.ReasoningEfforts),
			})
		}
	}
	if entry.DefaultModel != "" && !seen[entry.DefaultModel] {
		entry.Models = append([]AgentModelCatalogEntry{{ID: entry.DefaultModel, Name: entry.DefaultModel}}, entry.Models...)
	}
}

func extractDSHThinkingLevels(raw any) []string {
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
