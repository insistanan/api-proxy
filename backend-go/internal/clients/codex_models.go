package clients

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/protocol/codec"
)

// Codex 模型目录（models.json）管理：
// - 预设模板 + 少量可调字段生成模型元数据条目（与 DeepSeek 官方 Codex 接入文档的字段保持一致）
// - 按 slug upsert / delete，保留用户手工写入的未知字段与条目
// - setDefault 同步 config.toml 根级 model / model_catalog_json / model_reasoning_effort / service_tier
//
// Codex（0.144+）对条目的两条硬性约束，违反将导致 Codex 启动失败：
// - 每个条目必须携带 base_instructions 或 model_messages.instructions_template 之一；
//   自定义条目的指令从动态获取的内置清单复制，不在代码里硬编码大段提示词。
// - model_catalog_json 是整体替换语义：设置后内置模型全部失效，因此每次写入都保证
//   内置清单条目完整（未定制的内置条目跟随官方更新，已定制的保留）；目录删空时必须回退该配置键。

const (
	codexModelCatalogFileName = "models.json"

	codexRootKeyModel          = "model"
	codexRootKeyModelCatalog   = "model_catalog_json"
	codexRootKeyReasoningLevel = "model_reasoning_effort"
	codexRootKeyServiceTier    = "service_tier"

	codexMaxContextWindowLimit = 100000000
)

var (
	codexSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	codexRootKeys    = []string{codexRootKeyModel, codexRootKeyModelCatalog, codexRootKeyReasoningLevel, codexRootKeyServiceTier}
)

type SaveCodexModelCatalogRequest struct {
	Revision              string `json:"revision"`
	Action                string `json:"action"`
	Slug                  string `json:"slug"`
	DisplayName           string `json:"displayName"`
	Description           string `json:"description"`
	SupportsImage         bool   `json:"supportsImage"`
	SupportsFast          bool   `json:"supportsFast"`
	SupportsPersistent    bool   `json:"supportsPersistent"`
	ContextWindow         int64  `json:"contextWindow"`
	DefaultReasoningLevel string `json:"defaultReasoningLevel"`
	ReasoningEffort       string `json:"reasoningEffort"`
	ClearReasoningEffort  bool   `json:"clearReasoningEffort"`
	ServiceTier           string `json:"serviceTier"`
	ClearServiceTier      bool   `json:"clearServiceTier"`
}

type codexModelUpsertInput struct {
	Slug                  string
	DisplayName           string
	Description           string
	SupportsImage         bool
	SupportsFast          bool
	SupportsPersistent    bool
	ContextWindow         int64
	DefaultReasoningLevel string
}

type CodexModelCatalogResponse struct {
	Success    bool   `json:"success"`
	ModelsPath string `json:"modelsPath"`
	ConfigPath string `json:"configPath"`
}

// SaveCodexModelCatalog 在同一配置锁内更新模型目录及默认模型引用。
func SaveCodexModelCatalog(ctx context.Context, req SaveCodexModelCatalogRequest) (CodexModelCatalogResponse, error) {
	if err := validateCodexModelCatalogRequest(req); err != nil {
		return CodexModelCatalogResponse{}, err
	}
	codexSettingsMu.Lock()
	defer codexSettingsMu.Unlock()

	configPath, _, modelsPath, err := resolveCodexPaths()
	if err != nil {
		return CodexModelCatalogResponse{}, fmt.Errorf("解析 Codex 配置目录失败: %w", err)
	}
	config, configRaw, _, err := readCodexConfig(configPath)
	if err != nil {
		return CodexModelCatalogResponse{}, clientFileError(err)
	}
	modelsRaw, err := filetxn.Read(modelsPath)
	if err != nil {
		return CodexModelCatalogResponse{}, clientFileError(err)
	}
	if req.Revision == "" {
		return CodexModelCatalogResponse{}, &ClientRevisionError{cause: filetxn.ErrRevisionRequired}
	}
	if req.Revision != filetxn.RevisionSet(configRaw, modelsRaw) {
		return CodexModelCatalogResponse{}, &ClientRevisionError{cause: filetxn.ErrConflict}
	}
	response := CodexModelCatalogResponse{ModelsPath: modelsPath, ConfigPath: configPath}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if codexUsesExternalCatalog(config.ModelCatalogJSON, modelsPath) {
		return response, newCodexInputError("Codex 正在使用其他模型目录，请先在 config.toml 中核对 model_catalog_json")
	}
	switch req.Action {
	case "upsert", "resetBuiltin", "syncBuiltin", "enableCatalog":
		updated, err := prepareCodexCatalog(ctx, modelsPath, req)
		if err != nil {
			return response, err
		}
		if filetxn.Revision(updated.previous) != filetxn.Revision(modelsRaw) {
			return response, clientFileError(filetxn.ErrConflict)
		}
		nextConfig := configRaw
		if config.ModelCatalogJSON == "" {
			nextConfig, err = mergeCodexRootKey(configRaw, codexRootKeyModelCatalog, &modelsPath)
			if err != nil {
				return response, err
			}
		}
		// 先发布目录再启用引用。即使只补引用，也要校验目录没有被外部修改。
		if err := filetxn.Commit(
			filetxn.Change{Path: modelsPath, Previous: modelsRaw, Next: updated.data},
			filetxn.Change{Path: configPath, Previous: configRaw, Next: nextConfig},
		); err != nil {
			return response, clientFileError(err)
		}
	case "delete":
		updated, empty, err := deleteCodexModelCatalog(modelsPath, strings.TrimSpace(req.Slug))
		if err != nil {
			return response, err
		}
		if filetxn.Revision(updated.previous) != filetxn.Revision(modelsRaw) {
			return response, clientFileError(filetxn.ErrConflict)
		}
		nextConfig, err := cleanupCodexConfigAfterModelDelete(configRaw, strings.TrimSpace(req.Slug), empty)
		if err != nil {
			return response, err
		}
		// 先解除引用再删除条目；准备失败时两个文件都不写。
		if err := filetxn.Commit(
			filetxn.Change{Path: configPath, Previous: configRaw, Next: nextConfig},
			filetxn.Change{Path: modelsPath, Previous: modelsRaw, Next: updated.data},
		); err != nil {
			return response, clientFileError(err)
		}
	case "setDefault":
		if err := setCodexDefaultModel(ctx, configPath, modelsPath, strings.TrimSpace(req.Slug), strings.TrimSpace(req.ReasoningEffort), req.ClearReasoningEffort, strings.TrimSpace(req.ServiceTier), req.ClearServiceTier, req.Revision); err != nil {
			return response, err
		}
	}
	response.Success = true
	return response, nil
}

// CodexUserInputError 标识由请求参数导致的错误（应返回 400）。
type CodexUserInputError struct{ message string }

func (e CodexUserInputError) Error() string { return e.message }

func newCodexInputError(format string, args ...any) error {
	return CodexUserInputError{message: fmt.Sprintf(format, args...)}
}

func codexUsesExternalCatalog(configured, modelsPath string) bool {
	if configured == "" {
		return false
	}
	if filepath.IsLocal(configured) {
		configured = filepath.Join(filepath.Dir(modelsPath), configured)
	}
	rel, err := filepath.Rel(modelsPath, configured)
	return err != nil || rel != "."
}

func prepareCodexCatalog(ctx context.Context, modelsPath string, req SaveCodexModelCatalogRequest) (codexCatalogWriteResult, error) {
	// 旧目录只补引用，不要求安装 CLI，也不顺带更新内置模型。
	if req.Action == "enableCatalog" {
		catalog, err := readCodexModelCatalog(modelsPath)
		if err != nil {
			return codexCatalogWriteResult{}, err
		}
		return catalog.unchangedResult()
	}
	builtin, err := loadCodexBuiltinCatalog(ctx, true)
	if err != nil {
		return codexCatalogWriteResult{}, fmt.Errorf("获取 Codex 内置模型清单失败: %w", err)
	}
	switch req.Action {
	case "syncBuiltin":
		return syncCodexModelCatalog(modelsPath, builtin)
	case "resetBuiltin":
		return resetCodexBuiltinModel(modelsPath, strings.TrimSpace(req.Slug), builtin)
	default:
		return upsertCodexModelCatalog(modelsPath, codexModelUpsertInput{
			Slug:                  strings.TrimSpace(req.Slug),
			DisplayName:           strings.TrimSpace(req.DisplayName),
			Description:           strings.TrimSpace(req.Description),
			SupportsImage:         req.SupportsImage,
			SupportsFast:          req.SupportsFast,
			SupportsPersistent:    req.SupportsPersistent,
			ContextWindow:         req.ContextWindow,
			DefaultReasoningLevel: strings.TrimSpace(req.DefaultReasoningLevel),
		}, builtin)
	}
}

func (catalog *codexModelCatalog) unchangedResult() (codexCatalogWriteResult, error) {
	if len(catalog.entries) == 0 {
		return codexCatalogWriteResult{}, newCodexInputError("模型目录为空，请先添加模型")
	}
	for _, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return codexCatalogWriteResult{}, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(entry, &fields); err != nil {
			return codexCatalogWriteResult{}, newCodexInputError("无法解析模型条目: %v", err)
		}
		if strings.TrimSpace(meta.Slug) == "" || !codexFieldsHaveInstructions(fields) {
			return codexCatalogWriteResult{}, newCodexInputError("模型条目 %q 缺少名称或指令，请先修复 models.json", meta.Slug)
		}
	}
	return codexCatalogWriteResult{previous: catalog.raw, data: catalog.raw}, nil
}

func validateCodexModelCatalogRequest(req SaveCodexModelCatalogRequest) error {
	switch req.Action {
	case "syncBuiltin", "enableCatalog":
		return nil
	case "upsert", "delete", "setDefault", "resetBuiltin":
	default:
		return newCodexInputError("action 仅支持 upsert / delete / setDefault / syncBuiltin / resetBuiltin / enableCatalog")
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		return newCodexInputError("模型 slug 不能为空")
	}
	if !codexSlugPattern.MatchString(slug) {
		return newCodexInputError("slug 仅支持字母、数字、点、下划线和连字符，且以字母或数字开头")
	}
	if req.Action == "upsert" {
		if req.ContextWindow <= 0 || req.ContextWindow > codexMaxContextWindowLimit {
			return newCodexInputError("上下文窗口必须在 1 ~ %d 之间", codexMaxContextWindowLimit)
		}
	}
	if strings.TrimSpace(req.ReasoningEffort) != "" && req.ClearReasoningEffort {
		return newCodexInputError("reasoningEffort 与 clearReasoningEffort 不能同时设置")
	}
	serviceTier := strings.TrimSpace(req.ServiceTier)
	if serviceTier != "" && req.ClearServiceTier {
		return newCodexInputError("serviceTier 与 clearServiceTier 不能同时设置")
	}
	if serviceTier != "" && serviceTier != "fast" && serviceTier != "flex" {
		return newCodexInputError("serviceTier 仅支持 fast / flex")
	}
	return nil
}

// codexReasoningLevel 与 codexDefaultReasoningLevels 是自定义模型的固定推理档位骨架
// （与 DeepSeek 官方 Codex 接入文档的 supported_reasoning_levels 一致）。
type codexReasoningLevel struct {
	Effort      string `json:"effort"`
	Description string `json:"description"`
}

type codexServiceTier struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

const (
	codexPersistentEffort = "persistent"
	codexFastSpeedTier    = "fast"
	codexClockToolName    = "clock"
)

var (
	codexDefaultReasoningLevels = []codexReasoningLevel{
		{Effort: "low", Description: "Fast responses with lighter reasoning"},
		{Effort: "high", Description: "Extra high reasoning depth for complex problems"},
		{Effort: "max", Description: "Maximum reasoning depth for the hardest problems"},
	}
	codexPersistentReasoningLevel = codexReasoningLevel{
		Effort:      codexPersistentEffort,
		Description: "Keep working on long-running tasks",
	}
	codexFastServiceTier = codexServiceTier{
		ID:          "priority",
		Name:        "Fast",
		Description: "Fast mode",
	}
)

func codexIsFastTierID(tier string) bool {
	normalized := strings.ToLower(strings.TrimSpace(tier))
	return normalized == "priority" || normalized == "fast"
}

// codexEntryModelMessages 只解析自定义条目关心的指令字段，其余子结构原样透传。
type codexEntryModelMessages struct {
	InstructionsTemplate string `json:"instructions_template"`
}

// codexFieldsHaveInstructions 判断条目是否满足 Codex 的指令硬性要求：
// 携带 base_instructions 或含非空 instructions_template 的 model_messages。
func codexFieldsHaveInstructions(fields map[string]json.RawMessage) bool {
	if bi, ok := fields["base_instructions"]; ok && !bytes.Equal(bytes.TrimSpace(bi), []byte("null")) {
		return true
	}
	mm, ok := fields["model_messages"]
	if !ok || bytes.Equal(bytes.TrimSpace(mm), []byte("null")) {
		return false
	}
	var parsed codexEntryModelMessages
	return json.Unmarshal(mm, &parsed) == nil && parsed.InstructionsTemplate != ""
}

// codexCatalogModelEntry 是本功能管理的 models.json 条目字段全集。
// ModelMessages 原样透传（从内置清单复制，结构随 codex 版本演进，不逐字段建模）。
type codexCatalogModelEntry struct {
	Slug                           string                `json:"slug"`
	PreferWebsockets               bool                  `json:"prefer_websockets"`
	SupportVerbosity               bool                  `json:"support_verbosity"`
	DefaultVerbosity               string                `json:"default_verbosity"`
	ApplyPatchToolType             string                `json:"apply_patch_tool_type"`
	WebSearchToolType              string                `json:"web_search_tool_type"`
	InputModalities                []string              `json:"input_modalities"`
	SupportsImageDetailOriginal    bool                  `json:"supports_image_detail_original"`
	TruncationPolicy               codexTruncationPolicy `json:"truncation_policy"`
	SupportsParallelToolCalls      bool                  `json:"supports_parallel_tool_calls"`
	ToolMode                       *string               `json:"tool_mode"`
	MultiAgentVersion              string                `json:"multi_agent_version"`
	UseResponsesLite               bool                  `json:"use_responses_lite"`
	IncludeSkillsUsageInstructions bool                  `json:"include_skills_usage_instructions"`
	AutoReviewModelOverride        *string               `json:"auto_review_model_override"`
	ContextWindow                  int64                 `json:"context_window"`
	MaxContextWindow               int64                 `json:"max_context_window"`
	EffectiveContextWindowPercent  int                   `json:"effective_context_window_percent"`
	AutoCompactTokenLimit          *int64                `json:"auto_compact_token_limit"`
	CompHash                       string                `json:"comp_hash"`
	ReasoningSummaryFormat         string                `json:"reasoning_summary_format"`
	DefaultReasoningSummary        string                `json:"default_reasoning_summary"`
	DisplayName                    string                `json:"display_name"`
	Description                    string                `json:"description"`
	DefaultReasoningLevel          string                `json:"default_reasoning_level"`
	SupportedReasoningLevels       []codexReasoningLevel `json:"supported_reasoning_levels"`
	ShellType                      string                `json:"shell_type"`
	Visibility                     string                `json:"visibility"`
	MinimalClientVersion           string                `json:"minimal_client_version"`
	SupportedInAPI                 bool                  `json:"supported_in_api"`
	AvailabilityNux                *string               `json:"availability_nux"`
	Upgrade                        *string               `json:"upgrade"`
	Priority                       int                   `json:"priority"`
	ExperimentalSupportedTools     []string              `json:"experimental_supported_tools"`
	SupportsSearchTool             bool                  `json:"supports_search_tool"`
	AdditionalSpeedTiers           []string              `json:"additional_speed_tiers,omitempty"`
	ServiceTiers                   []codexServiceTier    `json:"service_tiers,omitempty"`
	DefaultServiceTier             *string               `json:"default_service_tier"`
	SupportsReasoningSummaries     bool                  `json:"supports_reasoning_summaries"`
	ModelMessages                  json.RawMessage       `json:"model_messages"`
}

type codexTruncationPolicy struct {
	Mode  string `json:"mode"`
	Limit int64  `json:"limit"`
}

// codexModelEntryMeta 从条目中提取的最小元数据集合，用于列表展示与更新校验。
type codexModelEntryMeta struct {
	Slug                     string                `json:"slug"`
	DisplayName              string                `json:"display_name"`
	Description              string                `json:"description"`
	InputModalities          []string              `json:"input_modalities"`
	ContextWindow            int64                 `json:"context_window"`
	MaxContextWindow         int64                 `json:"max_context_window"`
	DefaultReasoningLevel    string                `json:"default_reasoning_level"`
	SupportedReasoningLevels []codexReasoningLevel `json:"supported_reasoning_levels"`
	AdditionalSpeedTiers     []string              `json:"additional_speed_tiers"`
	ServiceTiers             []codexServiceTier    `json:"service_tiers"`
	DefaultServiceTier       *string               `json:"default_service_tier"`
	Priority                 int                   `json:"priority"`
	Visibility               string                `json:"visibility"`
	SupportsSearchTool       bool                  `json:"supports_search_tool"`
}

func (meta codexModelEntryMeta) hasEffort(effort string) bool {
	return codexReasoningLevelsHas(meta.SupportedReasoningLevels, effort)
}

func (meta codexModelEntryMeta) supportsFast() bool {
	if slices.ContainsFunc(meta.ServiceTiers, func(tier codexServiceTier) bool { return codexIsFastTierID(tier.ID) }) {
		return true
	}
	return slices.ContainsFunc(meta.AdditionalSpeedTiers, codexIsFastTierID)
}

func (meta codexModelEntryMeta) supportsPersistent() bool {
	return meta.hasEffort(codexPersistentEffort)
}

func (meta codexModelEntryMeta) view(builtin bool) CodexModelView {
	levels := make([]string, 0, len(meta.SupportedReasoningLevels))
	for _, level := range meta.SupportedReasoningLevels {
		levels = append(levels, level.Effort)
	}
	return CodexModelView{
		Slug:                  meta.Slug,
		DisplayName:           meta.DisplayName,
		Description:           meta.Description,
		SupportsImage:         slices.Contains(meta.InputModalities, "image"),
		SupportsFast:          meta.supportsFast(),
		SupportsPersistent:    meta.supportsPersistent(),
		ContextWindow:         meta.ContextWindow,
		DefaultReasoningLevel: meta.DefaultReasoningLevel,
		ReasoningLevels:       levels,
		SupportsSearchTool:    meta.SupportsSearchTool,
		Priority:              meta.Priority,
		Visibility:            meta.Visibility,
		Builtin:               builtin,
	}
}

// CodexModelView 是 GET /settings/codex 返回的模型条目视图。
type CodexModelView struct {
	Slug                  string   `json:"slug"`
	DisplayName           string   `json:"displayName"`
	Description           string   `json:"description"`
	SupportsImage         bool     `json:"supportsImage"`
	SupportsFast          bool     `json:"supportsFast"`
	SupportsPersistent    bool     `json:"supportsPersistent"`
	ContextWindow         int64    `json:"contextWindow"`
	DefaultReasoningLevel string   `json:"defaultReasoningLevel"`
	ReasoningLevels       []string `json:"reasoningLevels"`
	SupportsSearchTool    bool     `json:"supportsSearchTool"`
	Priority              int      `json:"priority"`
	Visibility            string   `json:"visibility"`
	Builtin               bool     `json:"builtin"`
	BuiltinModified       bool     `json:"builtinModified"`
}

type codexCatalogWriteResult struct {
	previous []byte
	data     []byte
}

func upsertCodexModelCatalog(modelsPath string, input codexModelUpsertInput, builtin *codexBuiltinCatalog) (codexCatalogWriteResult, error) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return codexCatalogWriteResult{}, err
	}
	if err := catalog.upsertModel(input, builtin); err != nil {
		return codexCatalogWriteResult{}, err
	}
	catalog.syncBuiltinEntries(builtin)
	return catalog.writeResult()
}

// deleteCodexModelCatalog 删除条目，第二返回值表示删除后目录是否为空
// （空目录会让 Codex 拒绝启动，调用方需同步回退 config.toml 的 model_catalog_json）。
func deleteCodexModelCatalog(modelsPath, slug string) (codexCatalogWriteResult, bool, error) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return codexCatalogWriteResult{}, false, err
	}
	if err := catalog.deleteModel(slug); err != nil {
		return codexCatalogWriteResult{}, false, err
	}
	result, err := catalog.writeResult()
	return result, err == nil && len(catalog.entries) == 0, err
}

// codexModelCatalog 是 models.json 的内存表示：
// doc 保留顶层未知字段，entries 为 models 数组的原始条目。
type codexModelCatalog struct {
	doc     map[string]json.RawMessage
	entries []json.RawMessage
	raw     []byte
	exists  bool
}

func readCodexModelCatalog(path string) (*codexModelCatalog, error) {
	raw, err := filetxn.Read(path)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return &codexModelCatalog{doc: map[string]json.RawMessage{}}, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, newCodexInputError("models.json JSON 格式无效: %v", err)
	}
	if doc == nil {
		doc = map[string]json.RawMessage{}
	}
	catalog := &codexModelCatalog{doc: doc, raw: raw, exists: true}
	if modelsRaw, ok := doc["models"]; ok && !bytes.Equal(bytes.TrimSpace(modelsRaw), []byte("null")) {
		if err := json.Unmarshal(modelsRaw, &catalog.entries); err != nil {
			return nil, newCodexInputError("models.json 的 models 字段无效: %v", err)
		}
	}
	return catalog, nil
}

func codexCatalogEntryMeta(raw json.RawMessage) (codexModelEntryMeta, error) {
	var meta codexModelEntryMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return codexModelEntryMeta{}, newCodexInputError("models.json 中存在无法解析的模型条目: %v", err)
	}
	return meta, nil
}

func (catalog *codexModelCatalog) findModel(slug string) (codexModelEntryMeta, error) {
	for _, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return codexModelEntryMeta{}, err
		}
		if meta.Slug == slug {
			return meta, nil
		}
	}
	return codexModelEntryMeta{}, newCodexInputError("模型 %s 不存在", slug)
}

// enableModelModes 为目录中指定模型按需补齐 Fast 或 Persistent 能力字段（仅增量开启，不改动其它字段）。
func (catalog *codexModelCatalog) enableModelModes(slug string, enableFast, enablePersistent bool, builtin *codexBuiltinCatalog) (bool, error) {
	if !enableFast && !enablePersistent {
		return false, nil
	}
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return false, err
		}
		if meta.Slug != slug {
			continue
		}
		needFast := enableFast && !meta.supportsFast()
		needPersistent := enablePersistent && !meta.supportsPersistent()
		if !needFast && !needPersistent {
			return false, nil
		}
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(entry, &fields); err != nil {
			return false, newCodexInputError("解析模型 %s 条目失败: %v", slug, err)
		}
		if needPersistent {
			nextLevels, _ := codexReasoningLevelsWithPersistent(meta.SupportedReasoningLevels, true)
			fields["supported_reasoning_levels"] = codec.MustMarshal(nextLevels)
			if existingMessages, ok := fields["model_messages"]; ok && codexJSONHasValue(existingMessages) {
				fields["model_messages"] = mergeCodexPersistentMessages(existingMessages, builtin)
			}
			if tools, updated := ensureCodexExperimentalTool(fields["experimental_supported_tools"], codexClockToolName); updated {
				fields["experimental_supported_tools"] = codec.MustMarshal(tools)
			}
		}
		if needFast {
			serviceTiers, speedTiers := codexFastTiers(meta.ServiceTiers, meta.AdditionalSpeedTiers, true)
			fields["service_tiers"] = codec.MustMarshal(serviceTiers)
			fields["additional_speed_tiers"] = codec.MustMarshal(speedTiers)
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			return false, fmt.Errorf("编码模型条目失败: %w", err)
		}
		catalog.entries[index] = encoded
		return true, nil
	}
	return false, newCodexInputError("模型 %s 不存在", slug)
}

func (catalog *codexModelCatalog) modelViews(builtin *codexBuiltinCatalog) []CodexModelView {
	state, synced := catalog.builtinSyncEntries()
	views := make([]CodexModelView, 0, len(catalog.entries))
	for _, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		view := meta.view(builtin != nil && builtin.has(meta.Slug))
		if view.Builtin {
			baseline := state[meta.Slug]
			if !synced {
				baseline = codexEntryDigest(builtin.index[meta.Slug])
			}
			view.BuiltinModified = baseline != codexEntryDigest(entry)
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Slug < views[j].Slug })
	return views
}

// upsertModel 按 slug 新增或更新条目：
// 新增时从内置清单复制 model_messages 并套用固定骨架；更新时仅覆盖可调字段，保留其余字段，
// 缺失指令字段的坏条目（旧版本写入）会顺带补全。
func (catalog *codexModelCatalog) upsertModel(input codexModelUpsertInput, builtin *codexBuiltinCatalog) error {
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return err
		}
		if meta.Slug != input.Slug {
			continue
		}
		return catalog.updateModel(index, meta, input, builtin)
	}

	if builtin == nil {
		return fmt.Errorf("内置模型清单不可用，无法为新条目复制 model_messages")
	}
	// 首次定制尚未写入 models.json 的内置模型时，先同步官方基线与摘要，再应用用户修改，
	// 保证该条目按“内置 · 已定制”落盘且后续可恢复官方版本。
	if builtin.has(input.Slug) {
		catalog.syncBuiltinEntries(builtin)
		for index, entry := range catalog.entries {
			meta, err := codexCatalogEntryMeta(entry)
			if err != nil {
				return err
			}
			if meta.Slug == input.Slug {
				return catalog.updateModel(index, meta, input, builtin)
			}
		}
	}
	messages, err := builtin.modelMessages()
	if err != nil {
		return fmt.Errorf("获取指令模板失败: %w", err)
	}
	if input.SupportsPersistent {
		messages = mergeCodexPersistentMessages(messages, builtin)
	}
	entry := buildCodexModelEntry(input, messages)
	if input.DefaultReasoningLevel != "" && !codexReasoningLevelsHas(entry.SupportedReasoningLevels, input.DefaultReasoningLevel) {
		return newCodexInputError("模型 %s 不支持推理档位 %q", input.Slug, input.DefaultReasoningLevel)
	}
	// 统一走 map 序列化，保证多次保存的键序稳定（按字母序）。
	fields, err := codexEntryFieldMap(entry)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("编码模型条目失败: %w", err)
	}
	catalog.entries = append(catalog.entries, encoded)
	return nil
}

func (catalog *codexModelCatalog) updateModel(index int, meta codexModelEntryMeta, input codexModelUpsertInput, builtin *codexBuiltinCatalog) error {
	nextLevels, levelsChanged := codexReasoningLevelsWithPersistent(meta.SupportedReasoningLevels, input.SupportsPersistent)
	if input.DefaultReasoningLevel != "" && !codexReasoningLevelsHas(nextLevels, input.DefaultReasoningLevel) {
		return newCodexInputError("模型 %s 不支持推理档位 %q", input.Slug, input.DefaultReasoningLevel)
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(catalog.entries[index], &fields); err != nil {
		return newCodexInputError("解析模型 %s 条目失败: %v", input.Slug, err)
	}
	if !codexFieldsHaveInstructions(fields) {
		if builtin == nil {
			return fmt.Errorf("模型 %s 缺少指令字段且内置清单不可用，无法修复条目", input.Slug)
		}
		messages, err := builtin.modelMessages()
		if err != nil {
			return fmt.Errorf("获取指令模板失败: %w", err)
		}
		fields["model_messages"] = messages
	}
	displayName := input.DisplayName
	if displayName == "" {
		displayName = input.Slug
	}
	overrides := map[string]any{
		"display_name":                   displayName,
		"input_modalities":               codexInputModalities(input.SupportsImage),
		"supports_image_detail_original": input.SupportsImage,
		"context_window":                 input.ContextWindow,
		"max_context_window":             max(meta.MaxContextWindow, input.ContextWindow),
	}
	if input.Description != "" {
		overrides["description"] = input.Description
	}
	if input.DefaultReasoningLevel != "" {
		overrides["default_reasoning_level"] = input.DefaultReasoningLevel
	}
	if levelsChanged {
		overrides["supported_reasoning_levels"] = nextLevels
	}
	if input.SupportsPersistent {
		if existingMessages, ok := fields["model_messages"]; ok && codexJSONHasValue(existingMessages) {
			fields["model_messages"] = mergeCodexPersistentMessages(existingMessages, builtin)
		}
		if tools, updated := ensureCodexExperimentalTool(fields["experimental_supported_tools"], codexClockToolName); updated {
			overrides["experimental_supported_tools"] = tools
		}
	}
	if input.SupportsFast != meta.supportsFast() {
		serviceTiers, speedTiers := codexFastTiers(meta.ServiceTiers, meta.AdditionalSpeedTiers, input.SupportsFast)
		overrides["service_tiers"] = serviceTiers
		overrides["additional_speed_tiers"] = speedTiers
		if !input.SupportsFast && meta.DefaultServiceTier != nil && codexIsFastTierID(*meta.DefaultServiceTier) {
			overrides["default_service_tier"] = nil
		}
	}
	for key, value := range overrides {
		fields[key] = codec.MustMarshal(value)
	}
	updated, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("编码模型条目失败: %w", err)
	}
	catalog.entries[index] = updated
	return nil
}

func (catalog *codexModelCatalog) deleteModel(slug string) error {
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return err
		}
		if meta.Slug == slug {
			catalog.entries = append(catalog.entries[:index], catalog.entries[index+1:]...)
			if state, synced := catalog.builtinSyncEntries(); synced {
				delete(state, slug)
				catalog.setBuiltinSyncEntries(state)
			}
			return nil
		}
	}
	return newCodexInputError("模型 %s 不存在", slug)
}

func (catalog *codexModelCatalog) writeResult() (codexCatalogWriteResult, error) {
	encoded, err := catalog.encode()
	if err != nil {
		return codexCatalogWriteResult{}, fmt.Errorf("编码 models.json 失败: %w", err)
	}
	return codexCatalogWriteResult{previous: catalog.raw, data: encoded}, nil
}

func (catalog *codexModelCatalog) encode() ([]byte, error) {
	if catalog.doc == nil {
		catalog.doc = map[string]json.RawMessage{}
	}
	entries := catalog.entries
	if entries == nil {
		entries = []json.RawMessage{}
	}
	encodedModels, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	catalog.doc["models"] = encodedModels
	encoded, err := json.MarshalIndent(catalog.doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
