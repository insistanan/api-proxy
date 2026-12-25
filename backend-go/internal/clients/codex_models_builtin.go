package clients

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
)

// codexBuiltinCatalog 是通过 `codex debug models` 动态获取的内置模型清单。
// 不硬编码内置模型：不同 codex 版本的清单与指令模板不同，以运行时实际输出为准。
type codexBuiltinCatalog struct {
	entries []json.RawMessage
	index   map[string]json.RawMessage
}

func (b *codexBuiltinCatalog) has(slug string) bool {
	_, ok := b.index[slug]
	return ok
}

func (b *codexBuiltinCatalog) entryMeta(slug string) (codexModelEntryMeta, error) {
	raw, ok := b.index[slug]
	if !ok {
		return codexModelEntryMeta{}, newCodexInputError("模型 %s 不存在", slug)
	}
	return codexCatalogEntryMeta(raw)
}

// modelMessages 挑选一份通用指令模板作为自定义条目的 model_messages 来源：
// 优先 gpt-5.6-*（无插值变量、指令最新），否则退回第一个携带非空模板的条目。
func (b *codexBuiltinCatalog) modelMessages() (json.RawMessage, error) {
	var fallback json.RawMessage
	for _, entry := range b.entries {
		var wrapper struct {
			Slug          string          `json:"slug"`
			ModelMessages json.RawMessage `json:"model_messages"`
		}
		if err := json.Unmarshal(entry, &wrapper); err != nil || len(wrapper.ModelMessages) == 0 {
			continue
		}
		var parsed codexEntryModelMessages
		if err := json.Unmarshal(wrapper.ModelMessages, &parsed); err != nil || parsed.InstructionsTemplate == "" {
			continue
		}
		raw := append(json.RawMessage(nil), wrapper.ModelMessages...)
		if fallback == nil {
			fallback = raw
		}
		if strings.HasPrefix(wrapper.Slug, "gpt-5.6-") {
			return raw, nil
		}
	}
	if fallback == nil {
		return nil, fmt.Errorf("内置清单中没有任何携带 model_messages.instructions_template 的条目")
	}
	return fallback, nil
}

// persistentMessages 从内置清单中提取 Persistent 模式所需的指令字段
// （persistent_instructions / persistent_turn_budget），随本地 Codex 版本动态获取，不硬编码。
func (b *codexBuiltinCatalog) persistentMessages() map[string]json.RawMessage {
	if b == nil {
		return nil
	}
	var fallback map[string]json.RawMessage
	for _, entry := range b.entries {
		var wrapper struct {
			ModelMessages map[string]json.RawMessage `json:"model_messages"`
		}
		if err := json.Unmarshal(entry, &wrapper); err != nil || len(wrapper.ModelMessages) == 0 {
			continue
		}
		extracted := map[string]json.RawMessage{}
		for _, key := range []string{"persistent_instructions", "persistent_turn_budget"} {
			raw, ok := wrapper.ModelMessages[key]
			if ok && codexJSONHasValue(raw) {
				extracted[key] = append(json.RawMessage(nil), raw...)
			}
		}
		if len(extracted) == 2 {
			return extracted
		}
		if len(extracted) > 0 && fallback == nil {
			fallback = extracted
		}
	}
	return fallback
}

// builtinViews 输出内置清单视图（含 visibility=hide 条目，展示与否由前端决定）。
func (b *codexBuiltinCatalog) builtinViews() []CodexModelView {
	views := make([]CodexModelView, 0, len(b.entries))
	for _, entry := range b.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		views = append(views, meta.view(true))
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Slug < views[j].Slug })
	return views
}

// codexProbeConfigTOML 用于隔离探测 `codex debug models` 时的最小配置：
// 显式关闭后台守护进程、Statsig 与各类遥测/更新检查，避免网络受限时卡在初始化超时。
const codexProbeConfigTOML = `check_for_update_on_startup = false

[analytics]
enabled = false

[feedback]
enabled = false

[otel]
exporter = "none"
trace_exporter = "none"
metrics_exporter = "none"
log_user_prompt = false

[features]
daemon_auto_start = false
statsig_gates = false
in_app_updates = false
`

// envWithOverride 替换或追加环境变量，避免 Windows 下重复键导致子进程读到旧值。
func envWithOverride(environ []string, key, value string) []string {
	prefix := key + "="
	result := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		if len(entry) >= len(prefix) && strings.EqualFold(entry[:len(prefix)], prefix) {
			continue
		}
		result = append(result, entry)
	}
	return append(result, prefix+value)
}

// fetchCodexBuiltinCatalog 在隔离的 CODEX_HOME 下执行 `codex debug models` 获取内置清单。
// 必须用隔离目录：model_catalog_json 是替换语义，用户已设置时直接执行会输出用户目录。
// 包级变量便于测试注入。
var fetchCodexBuiltinCatalog = func(ctx context.Context) (*codexBuiltinCatalog, error) {
	executable, err := exec.LookPath("codex")
	if err != nil {
		return nil, fmt.Errorf("未找到 codex 命令，无法获取内置模型清单: %w", err)
	}
	home, err := os.MkdirTemp("", "codex-home-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时 CODEX_HOME 失败: %w", err)
	}
	defer os.RemoveAll(home)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(codexProbeConfigTOML), 0600); err != nil {
		return nil, fmt.Errorf("写入临时 Codex 配置失败: %w", err)
	}

	cmd := localToolCommand(ctx, executable, "debug", "models")
	cmd.Env = envWithOverride(os.Environ(), "CODEX_HOME", home)
	stdout, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("codex debug models 执行失败: %v: %s", err, bytes.TrimSpace(exitErr.Stderr))
		}
		return nil, fmt.Errorf("codex debug models 执行失败: %w", err)
	}
	var doc struct {
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(stdout, &doc); err != nil {
		return nil, fmt.Errorf("解析 codex debug models 输出失败: %w", err)
	}
	if len(doc.Models) == 0 {
		return nil, fmt.Errorf("codex debug models 输出为空，无法获取内置模型清单")
	}
	catalog := &codexBuiltinCatalog{entries: doc.Models, index: make(map[string]json.RawMessage, len(doc.Models))}
	for _, entry := range doc.Models {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return nil, fmt.Errorf("内置清单条目无法解析: %w", err)
		}
		catalog.index[meta.Slug] = entry
	}
	return catalog, nil
}

const codexBuiltinCacheTTL = 5 * time.Minute

var (
	codexBuiltinMu    sync.Mutex
	codexBuiltinCache *codexBuiltinCatalog
	codexBuiltinAt    time.Time
)

// loadCodexBuiltinCatalog 返回内置清单，带进程内缓存。
// 写入操作（upsert / setDefault）必须 force 刷新，避免 codex 升级后抄到陈旧指令。
func loadCodexBuiltinCatalog(ctx context.Context, force bool) (*codexBuiltinCatalog, error) {
	codexBuiltinMu.Lock()
	defer codexBuiltinMu.Unlock()
	if !force && codexBuiltinCache != nil && time.Since(codexBuiltinAt) < codexBuiltinCacheTTL {
		return codexBuiltinCache, nil
	}
	catalog, err := fetchCodexBuiltinCatalog(ctx)
	if err != nil {
		return nil, err
	}
	codexBuiltinCache = catalog
	codexBuiltinAt = time.Now()
	return catalog, nil
}

func codexEntryFieldMap(entry codexCatalogModelEntry) (map[string]json.RawMessage, error) {
	encoded, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func codexInputModalities(supportsImage bool) []string {
	if supportsImage {
		return []string{"text", "image"}
	}
	return []string{"text"}
}

// buildCodexModelEntry 基于用户输入与固定骨架生成完整条目；messages 为从内置清单复制的指令模板。
// 固定骨架决策：supports_search_tool=false（web_search 是 OpenAI 特有工具，第三方模型默认不启用）、
// priority=99（自定义模型排在内置模型之后）、推理档位固定 low/high/max、默认档位 high。
func buildCodexModelEntry(input codexModelUpsertInput, messages json.RawMessage) codexCatalogModelEntry {
	displayName := input.DisplayName
	if displayName == "" {
		displayName = input.Slug
	}
	reasoningLevel := input.DefaultReasoningLevel
	if reasoningLevel == "" {
		reasoningLevel = "high"
	}
	reasoningLevels, _ := codexReasoningLevelsWithPersistent(codexDefaultReasoningLevels, input.SupportsPersistent)
	tools := []string{}
	if input.SupportsPersistent {
		tools = append(tools, codexClockToolName)
	}
	var serviceTiers []codexServiceTier
	var speedTiers []string
	if input.SupportsFast {
		serviceTiers = []codexServiceTier{codexFastServiceTier}
		speedTiers = []string{codexFastSpeedTier}
	}
	return codexCatalogModelEntry{
		Slug:                           input.Slug,
		PreferWebsockets:               false,
		SupportVerbosity:               true,
		DefaultVerbosity:               "low",
		ApplyPatchToolType:             "freeform",
		WebSearchToolType:              "text",
		InputModalities:                codexInputModalities(input.SupportsImage),
		SupportsImageDetailOriginal:    input.SupportsImage,
		TruncationPolicy:               codexTruncationPolicy{Mode: "tokens", Limit: 10000},
		SupportsParallelToolCalls:      true,
		ToolMode:                       nil,
		MultiAgentVersion:              "v2",
		UseResponsesLite:               false,
		IncludeSkillsUsageInstructions: false,
		AutoReviewModelOverride:        nil,
		ContextWindow:                  input.ContextWindow,
		MaxContextWindow:               input.ContextWindow,
		EffectiveContextWindowPercent:  95,
		AutoCompactTokenLimit:          nil,
		CompHash:                       "3000",
		ReasoningSummaryFormat:         "experimental",
		DefaultReasoningSummary:        "none",
		DisplayName:                    displayName,
		Description:                    input.Description,
		DefaultReasoningLevel:          reasoningLevel,
		SupportedReasoningLevels:       reasoningLevels,
		ShellType:                      "shell_command",
		Visibility:                     "list",
		MinimalClientVersion:           "0.144.0",
		SupportedInAPI:                 true,
		AvailabilityNux:                nil,
		Upgrade:                        nil,
		Priority:                       99,
		ExperimentalSupportedTools:     tools,
		SupportsSearchTool:             false,
		AdditionalSpeedTiers:           speedTiers,
		ServiceTiers:                   serviceTiers,
		DefaultServiceTier:             nil,
		SupportsReasoningSummaries:     true,
		ModelMessages:                  messages,
	}
}

func codexReasoningLevelsHas(levels []codexReasoningLevel, effort string) bool {
	return slices.ContainsFunc(levels, func(level codexReasoningLevel) bool { return level.Effort == effort })
}

func codexReasoningLevelsWithPersistent(levels []codexReasoningLevel, enabled bool) ([]codexReasoningLevel, bool) {
	has := codexReasoningLevelsHas(levels, codexPersistentEffort)
	if enabled == has {
		return levels, false
	}
	if enabled {
		next := make([]codexReasoningLevel, 0, len(levels)+1)
		next = append(next, levels...)
		next = append(next, codexPersistentReasoningLevel)
		return next, true
	}
	next := make([]codexReasoningLevel, 0, len(levels))
	for _, level := range levels {
		if level.Effort != codexPersistentEffort {
			next = append(next, level)
		}
	}
	return next, true
}

func codexFastTiers(existingService []codexServiceTier, existingSpeed []string, enabled bool) ([]codexServiceTier, []string) {
	service := reconcileFastTiers(existingService,
		func(tier codexServiceTier) bool { return codexIsFastTierID(tier.ID) }, codexFastServiceTier, enabled)
	speed := reconcileFastTiers(existingSpeed, codexIsFastTierID, codexFastSpeedTier, enabled)
	return service, speed
}

func reconcileFastTiers[T any](existing []T, isFast func(T) bool, fallback T, enabled bool) []T {
	tiers := make([]T, 0, len(existing)+1)
	hasFast := false
	for _, tier := range existing {
		if isFast(tier) {
			if enabled {
				tiers = append(tiers, tier)
				hasFast = true
			}
			continue
		}
		tiers = append(tiers, tier)
	}
	if enabled && !hasFast {
		tiers = append(tiers, fallback)
	}
	return tiers
}

func mergeCodexPersistentMessages(raw json.RawMessage, builtin *codexBuiltinCatalog) json.RawMessage {
	extra := builtin.persistentMessages()
	if len(extra) == 0 {
		return raw
	}
	var messages map[string]json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil || messages == nil {
		return raw
	}
	changed := false
	for key, value := range extra {
		if !codexJSONHasValue(messages[key]) {
			messages[key] = value
			changed = true
		}
	}
	if !changed {
		return raw
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		return raw
	}
	return encoded
}

func codexJSONHasValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func ensureCodexExperimentalTool(raw json.RawMessage, tool string) ([]string, bool) {
	var tools []string
	if codexJSONHasValue(raw) {
		if err := json.Unmarshal(raw, &tools); err != nil {
			return nil, false
		}
	}
	if slices.Contains(tools, tool) {
		return tools, false
	}
	return append(tools, tool), true
}

// codexBuiltinSyncField 是 models.json 顶层私有字段，记录上次同步时各内置条目的内容摘要。
// Codex 读取模型目录时忽略未知字段，该字段只用于判断条目是否被用户改过。
const codexBuiltinSyncField = "api_proxy_builtin_sync"

type codexBuiltinSyncDoc struct {
	Entries map[string]string `json:"entries"`
}

// syncCodexModelCatalog 只刷新内置条目；目录不存在或为空时不做任何写入
// （此时 Codex 直接使用自带清单，无需快照）。
func syncCodexModelCatalog(modelsPath string, builtin *codexBuiltinCatalog) (codexCatalogWriteResult, bool, error) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return codexCatalogWriteResult{}, false, err
	}
	if !catalog.exists || len(catalog.entries) == 0 {
		return codexCatalogWriteResult{}, false, nil
	}
	if !catalog.syncBuiltinEntries(builtin) {
		return codexCatalogWriteResult{}, false, nil
	}
	result, err := catalog.writeResult()
	return result, err == nil, err
}

// resetCodexBuiltinModel 把已定制的内置条目恢复为当前官方版本，之后重新跟随内置清单同步。
func resetCodexBuiltinModel(modelsPath, slug string, builtin *codexBuiltinCatalog) (codexCatalogWriteResult, error) {
	catalog, err := readCodexModelCatalog(modelsPath)
	if err != nil {
		return codexCatalogWriteResult{}, err
	}
	// 先同步建立记录，避免首次同步把其余条目误判为已定制。
	catalog.syncBuiltinEntries(builtin)
	if err := catalog.resetBuiltinModel(slug, builtin); err != nil {
		return codexCatalogWriteResult{}, err
	}
	return catalog.writeResult()
}

func (catalog *codexModelCatalog) resetBuiltinModel(slug string, builtin *codexBuiltinCatalog) error {
	latest, ok := builtin.index[slug]
	if !ok {
		return newCodexInputError("模型 %s 不是 Codex 内置模型", slug)
	}
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			return err
		}
		if meta.Slug != slug {
			continue
		}
		catalog.entries[index] = latest
		state, _ := catalog.builtinSyncEntries()
		state[slug] = codexEntryDigest(latest)
		catalog.setBuiltinSyncEntries(state)
		return nil
	}
	return newCodexInputError("模型 %s 不存在", slug)
}

// syncBuiltinEntries 用最新内置清单刷新内置条目并补齐缺失项，返回文件内容是否变化。
// 条目内容与上次同步记录一致（旧数据没有记录时要求与最新条目完全一致）视为未修改，
// 直接替换成最新条目；用户改过的条目保留并清除其同步记录，自定义条目不动。
// model_catalog_json 对 Codex 是整体替换语义：设置后未写入的内置模型将不可见，
// 因此每次写入都保证内置清单完整。
func (catalog *codexModelCatalog) syncBuiltinEntries(builtin *codexBuiltinCatalog) bool {
	if builtin == nil {
		return false
	}
	state, synced := catalog.builtinSyncEntries()
	firstSync := !synced
	next := make(map[string]string, len(builtin.index))
	changed := false
	existing := make(map[string]struct{}, len(catalog.entries))
	for index, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		existing[meta.Slug] = struct{}{}
		latest, ok := builtin.index[meta.Slug]
		if !ok {
			continue
		}
		if !codexBuiltinEntryUnmodified(entry, state[meta.Slug], firstSync) {
			continue
		}
		if !bytes.Equal(bytes.TrimSpace(entry), bytes.TrimSpace(latest)) {
			catalog.entries[index] = latest
			changed = true
		}
		next[meta.Slug] = codexEntryDigest(latest)
	}
	for _, entry := range builtin.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		if _, ok := existing[meta.Slug]; ok {
			continue
		}
		catalog.entries = append(catalog.entries, entry)
		next[meta.Slug] = codexEntryDigest(entry)
		changed = true
	}
	if firstSync || !maps.Equal(state, next) {
		catalog.setBuiltinSyncEntries(next)
		changed = true
	}
	return changed
}

// builtinPendingUpdates 统计下次同步会更新或补齐的内置条目数（自定义条目不计）。
func (catalog *codexModelCatalog) builtinPendingUpdates(builtin *codexBuiltinCatalog) int {
	if builtin == nil || !catalog.exists || len(catalog.entries) == 0 {
		return 0
	}
	state, synced := catalog.builtinSyncEntries()
	firstSync := !synced
	count := 0
	seen := make(map[string]struct{}, len(catalog.entries))
	for _, entry := range catalog.entries {
		meta, err := codexCatalogEntryMeta(entry)
		if err != nil {
			continue
		}
		seen[meta.Slug] = struct{}{}
		latest, ok := builtin.index[meta.Slug]
		if !ok {
			continue
		}
		if !codexBuiltinEntryUnmodified(entry, state[meta.Slug], firstSync) {
			continue
		}
		if !bytes.Equal(bytes.TrimSpace(entry), bytes.TrimSpace(latest)) {
			count++
		}
	}
	for _, entry := range builtin.entries {
		if meta, err := codexCatalogEntryMeta(entry); err == nil {
			if _, ok := seen[meta.Slug]; !ok {
				count++
			}
		}
	}
	return count
}

// codexBuiltinEntryUnmodified 判断内置条目是否仍未被用户修改：
// 首次同步（没有同步记录）时视为未修改，把旧数据一次性对齐到当前内置清单；
// 之后比较内容摘要，摘要不一致说明用户改过，保留原条目。
func codexBuiltinEntryUnmodified(entry json.RawMessage, recordedDigest string, firstSync bool) bool {
	if firstSync {
		return true
	}
	digest := codexEntryDigest(entry)
	if digest == "" {
		return false
	}
	return recordedDigest == digest
}

// codexEntryDigest 对条目做稳定摘要：解析后重新序列化（键排序、去空白），
// 避免仅因格式差异判定为用户修改。
func codexEntryDigest(raw json.RawMessage) string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return ""
	}
	sum := sha256.Sum256(codec.MustMarshal(value))
	return hex.EncodeToString(sum[:])
}

// builtinSyncEntries 返回同步记录；第二返回值表示是否同步过。
// 同步过但记录为空（内置条目全部被定制）与从未同步要区分开，否则下次同步会覆盖定制内容。
func (catalog *codexModelCatalog) builtinSyncEntries() (map[string]string, bool) {
	raw, ok := catalog.doc[codexBuiltinSyncField]
	if !ok {
		return map[string]string{}, false
	}
	var doc codexBuiltinSyncDoc
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Entries == nil {
		return map[string]string{}, false
	}
	return doc.Entries, true
}

func (catalog *codexModelCatalog) setBuiltinSyncEntries(entries map[string]string) {
	if catalog.doc == nil {
		catalog.doc = map[string]json.RawMessage{}
	}
	if entries == nil {
		entries = map[string]string{}
	}
	catalog.doc[codexBuiltinSyncField] = codec.MustMarshal(codexBuiltinSyncDoc{Entries: entries})
}
