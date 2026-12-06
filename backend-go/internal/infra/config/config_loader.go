package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

const (
	currentConfigSchema = 1
	maxBackups          = 10
	keyRecoveryTime     = 3 * time.Minute
	maxFailureCount     = 3

	// reloadDebounce 合并 watcher 短时间事件后重读目标文件的等待窗口：
	// 一次外部保存可能触发 Write+Create+Rename 多个事件，原子替换至少
	// 触发 Create+Rename；等待窗口合并为一次重载。有上限，不会无限推迟。
	reloadDebounce = 100 * time.Millisecond
)

type ConfigReloadStatus struct {
	Revision    string    `json:"revision"`
	LastAttempt time.Time `json:"lastAttempt"`
	LastSuccess time.Time `json:"lastSuccess"`
	Error       string    `json:"error,omitempty"`
}

func (cm *ConfigManager) GetReloadStatus() ConfigReloadStatus {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	status := cm.reloadStatus
	status.Revision = cm.persistedDigest
	return status
}

// NewConfigManager 创建配置管理器
func NewConfigManager(configFile string) (*ConfigManager, error) {
	cm := &ConfigManager{
		configFile:      configFile,
		failedKeysCache: make(map[string]*FailedKey),
		keyRecoveryTime: keyRecoveryTime,
		maxFailureCount: maxFailureCount,
		stopChan:        make(chan struct{}),
		disguiseChanges: make(chan struct{}, 1),
	}

	// 加载配置
	if err := cm.loadConfig(); err != nil {
		return nil, err
	}
	cm.reloadStatus.LastSuccess = time.Now().UTC()

	// 启动文件监听（失败显式返回：配置热重载是部署行为的一部分，
	// 静默降级会让"改了配置不生效"难以排查）
	if err := cm.startWatcher(); err != nil {
		_ = cm.Close()
		return nil, fmt.Errorf("启动配置文件监听失败: %w", err)
	}

	// 启动定期清理
	cm.workers.Add(2)
	go cm.cleanupExpiredFailures()
	go cm.startChannelLifecycleWorker()

	return cm, nil
}

// configDigest 计算配置内容的摘要（仅用于版本比较，不输出配置原文）。
func configDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// loadConfig 启动加载：文件不存在时创建默认配置；存在时在临时候选中
// 解码、迁移、校验，全部通过才发布为当前快照。
func (cm *ConfigManager) loadConfig() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	data, err := os.ReadFile(cm.configFile)
	if os.IsNotExist(err) {
		return cm.createDefaultConfig()
	}
	if err != nil {
		return err
	}
	_, err = cm.applyConfigDataLocked(data)
	return err
}

// applyConfigDataLocked 统一启动和热重载的校验、迁移回写与快照发布。
// 摘要去重避免自身提交触发重复迁移；回写失败时保留旧快照。
// published 表示本次是否真的发布了新快照（摘要未变时为 false；直接发布或回写后发布时为 true），
// 供热重载区分"配置真的变了"与每分钟的无变化重同步。
func (cm *ConfigManager) applyConfigDataLocked(data []byte) (published bool, err error) {
	digest := configDigest(data)
	if digest == cm.persistedDigest {
		return false, nil
	}
	candidate, needSave, err := cm.prepareCandidate(data)
	if err != nil {
		return false, err
	}
	inheritRuntimePromotions(&candidate, cm.config)
	// 历史 Key 存在指标库时，用库里的注册项补齐候选（配置文件里已不含它们）。
	// 待同步快照是完整的已提交结果，不能再与可能过时的数据库合并。
	if cm.historicalKeysReady && cm.historicalKeyStore != nil && !candidate.HistoricalKeysPending {
		needsSync := false
		if mergeErr := cm.mergeHistoricalKeysLocked(&candidate, &needsSync); mergeErr != nil {
			return false, fmt.Errorf("读取历史 Key 失败，未发布新配置: %w", mergeErr)
		}
		candidate.HistoricalKeysPending = needsSync
	}
	if needSave || cm.historicalKeysReady && (candidate.HistoricalKeysPending || historicalKeysChanged(cm.config, candidate)) {
		if saveErr := cm.saveConfigRevisionLocked(candidate, digest); saveErr != nil {
			return false, saveErr
		}
		return true, nil
	}
	cm.publishConfigLocked(candidate)
	cm.persistedDigest = digest
	return true, nil
}

// 仅无版本文件允许一对一模型映射；保留其余原始字段供严格解码报错。
func migrateLegacyModelMappings(data []byte) ([]byte, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	changed := false
	for _, name := range []string{"upstream", "responsesUpstream", "geminiUpstream", "chatUpstream", "imagesUpstream", "embeddingsUpstream", "decisionsUpstream"} {
		raw, exists := root[name]
		if !exists {
			continue
		}
		var channels []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &channels); err != nil {
			return nil, err
		}
		listChanged := false
		for _, channel := range channels {
			raw, exists := channel["modelMapping"]
			if !exists {
				continue
			}
			var mapping map[string]json.RawMessage
			if err := json.Unmarshal(raw, &mapping); err != nil {
				return nil, err
			}
			mappingChanged := false
			for source, target := range mapping {
				if bytes.HasPrefix(bytes.TrimSpace(target), []byte(`"`)) {
					mapping[source] = append(append([]byte{'['}, target...), ']')
					mappingChanged = true
				}
			}
			if mappingChanged {
				encoded, err := json.Marshal(mapping)
				if err != nil {
					return nil, err
				}
				channel["modelMapping"] = encoded
				listChanged = true
			}
		}
		if listChanged {
			encoded, err := json.Marshal(channels)
			if err != nil {
				return nil, err
			}
			root[name], changed = encoded, true
		}
	}
	if !changed {
		return data, nil
	}
	return json.Marshal(root)
}

// 仅在读取配置文件时接收已退役字段，沿用 encoding/json 的字段名匹配和严格校验。
func decodeStoredConfig(data []byte, candidate *Config) (bool, error) {
	var stored struct {
		*Config
		IntentRouting json.RawMessage `json:"intentRouting"`
		Settings      struct {
			*SettingsConfig
			ContentSafety struct {
				*ContentSafetyConfig
				DangerousCmd struct {
					*DangerousCmdConfig
					Semantic json.RawMessage `json:"semantic"`
				} `json:"dangerousCmd"`
			} `json:"contentSafety"`
			// 旧版日志策略：保留期拆成三项，并带日志路径与指标持久化开关；现已收敛。
			Gateway struct {
				*GatewaySettings
				LogRuntimeRetentionDays   *int    `json:"logRuntimeRetentionDays"`
				LogCallRetentionDays      *int    `json:"logCallRetentionDays"`
				LogBodyRetentionDays      *int    `json:"logBodyRetentionDays"`
				MetricsPersistenceEnabled *bool   `json:"metricsPersistenceEnabled"`
				LogDBPath                 *string `json:"logDBPath"`
			} `json:"gateway"`
		} `json:"settings"`
	}
	stored.Config = candidate
	stored.Settings.SettingsConfig = &candidate.Settings
	stored.Settings.Gateway.GatewaySettings = &candidate.Settings.Gateway
	safety := &stored.Settings.ContentSafety
	safety.ContentSafetyConfig = &candidate.Settings.ContentSafety
	safety.DangerousCmd.DangerousCmdConfig = &candidate.Settings.ContentSafety.DangerousCmd
	if err := decodeStrictConfigJSON(data, &stored); err != nil {
		return false, err
	}
	return stored.IntentRouting != nil || safety.DangerousCmd.Semantic != nil ||
		stored.Settings.Gateway.LogRuntimeRetentionDays != nil ||
		stored.Settings.Gateway.LogCallRetentionDays != nil ||
		stored.Settings.Gateway.LogBodyRetentionDays != nil ||
		stored.Settings.Gateway.MetricsPersistenceEnabled != nil ||
		stored.Settings.Gateway.LogDBPath != nil, nil
}

// prepareCandidate 在临时候选中完成解码、默认值/旧格式迁移、归一化与
// 校验（R3：读者只能拿到完整旧快照或完整新快照，不存在边改边检查）。
// 返回 (候选配置, 是否需要回写, 错误)。错误时候选不发布。
func (cm *ConfigManager) prepareCandidate(data []byte) (Config, bool, error) {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return Config{}, false, proxyConfigErrorf("配置根节点必须是 JSON 对象")
	}
	var candidate Config
	var version struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return Config{}, false, fmt.Errorf("读取配置版本失败: %w", err)
	}
	if version.SchemaVersion == 0 {
		var err error
		data, err = migrateLegacyModelMappings(data)
		if err != nil {
			return Config{}, false, fmt.Errorf("迁移旧模型映射失败: %w", err)
		}
	}
	retiredSettings, err := decodeStoredConfig(data, &candidate)
	if err != nil {
		return Config{}, false, fmt.Errorf("配置 JSON 解析失败: %w", err)
	}
	if candidate.SchemaVersion < 0 || candidate.SchemaVersion > currentConfigSchema {
		return Config{}, false, proxyConfigErrorf("不支持的配置 schemaVersion: %d", candidate.SchemaVersion)
	}
	if err := validateFuzzyModeProtocols(&candidate); err != nil {
		return Config{}, false, err
	}
	if err := materializeFreeChannels(&candidate); err != nil {
		return Config{}, false, err
	}

	needSaveDefaults, err := applyConfigDefaultsTo(&candidate, data)
	if err != nil {
		return Config{}, false, err
	}
	needManagedMigration, err := migrateManagedSettings(&candidate, data)
	if err != nil {
		return Config{}, false, fmt.Errorf("迁移全局设置失败: %w", err)
	}
	needMigration := candidate.SchemaVersion == 0
	if needMigration {
		migrateOldFormatIn(&candidate)
		candidate.CurrentUpstream, candidate.CurrentResponsesUpstream = 0, 0
	}
	if clearRuntimePromotions(&candidate) {
		needMigration = true
	}
	needNormalization := normalizeChannelListsIn(&candidate)
	if normalizeClientDisguiseIn(&candidate) {
		needNormalization = true
	}
	// 旧相对路径只在读取边界转换一次，保存与运行时统一使用规范值。
	if path := candidate.Settings.Extensions.SkillsDir; path != "" && !filepath.IsAbs(path) {
		resolved, err := ResolveSkillsDir(path)
		if err != nil {
			return Config{}, false, err
		}
		candidate.Settings.Extensions.SkillsDir = resolved
		needNormalization = true
	}
	beforeValidation := cloneConfig(candidate)
	candidate.SchemaVersion = currentConfigSchema
	if err := validateConfig(&candidate); err != nil {
		return Config{}, false, err
	}
	needNormalization = needNormalization || !reflect.DeepEqual(beforeValidation, candidate)

	// 自检：没有配置 key 的渠道自动暂停
	needKeyCheck := validateChannelKeysIn(&candidate)

	return candidate, retiredSettings || needSaveDefaults || needManagedMigration || needMigration || needNormalization || needKeyCheck, nil
}

// reloadFromDisk 热重载（watcher 触发）：在临时候选中解码与校验，
// 成功才发布；任何失败保留最后一次有效快照并记录明确错误。
// 运行期间目标文件短暂缺失或内容不完整时同样保留有效快照；
// 后续有效文件出现时自然恢复（事件会再次触发重载）。
func (cm *ConfigManager) reloadFromDisk() (reloadErr error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.reloadStatus.LastAttempt = time.Now().UTC()
	defer func() {
		if reloadErr != nil {
			cm.reloadStatus.Error = reloadErr.Error()
		} else {
			cm.reloadStatus.Error = ""
			cm.reloadStatus.LastSuccess = cm.reloadStatus.LastAttempt
		}
	}()
	data, err := os.ReadFile(cm.configFile)
	if os.IsNotExist(err) {
		log.Printf("[Config-Watcher] 警告: 配置文件暂时缺失，保留当前有效快照: %v", err)
		return fmt.Errorf("配置文件暂时缺失，保留当前有效快照: %w", err)
	}
	if err != nil {
		return err
	}
	published, err := cm.applyConfigDataLocked(data)
	if err != nil {
		return err
	}
	// 每分钟 resync 会重复读到同一份配置；摘要未变时 applyConfigDataLocked
	// 不会发布新快照，此时不能再报"配置已重载"，否则日志被空重载淹没。
	if published {
		log.Printf("[Config-Watcher] 配置已重载")
	}
	return nil
}

// createDefaultConfig 创建默认配置
func (cm *ConfigManager) createDefaultConfig() error {
	defaultConfig := Config{
		FuzzyModeEnabled: true,
		Insights:         DefaultInsightsSettings(),
		Settings: SettingsConfig{
			ContentSafety: DefaultContentSafetyConfig(),
			Disguise:      DisguiseSettings{AutoUpdateFromRegistry: true},
		},
	}
	for _, set := range defaultConfig.channelSets() {
		*set.upstreams = []UpstreamConfig{}
		*set.pools = []ChannelPool{defaultChannelPool()}
		*set.loadBalance = "failover"
	}

	if _, err := migrateManagedSettings(&defaultConfig, []byte(`{}`)); err != nil {
		return fmt.Errorf("迁移旧环境配置失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(cm.configFile), 0755); err != nil {
		return err
	}

	return cm.saveConfigLocked(defaultConfig)
}

// applyConfigDefaultsTo 应用配置默认值到候选（在候选上进行，不触碰当前快照）。
// rawJSON: 原始 JSON 数据，用于检测字段是否存在
// 返回是否需要保存迁移结果；格式或分组校验失败时不发布候选。
func applyConfigDefaultsTo(candidate *Config, rawJSON []byte) (bool, error) {
	needSave := false

	// 七组渠道都按配置顺序故障转移，统一迁移历史上的其他模式。
	for _, set := range candidate.channelSets() {
		if *set.loadBalance == "" || (candidate.SchemaVersion == 0 && *set.loadBalance != "failover") {
			*set.loadBalance = "failover"
			needSave = true
		}
	}

	// 只解码需要区分“缺失”和“零值”的字段，避免逐层重复解析同一份配置。
	var fields struct {
		FuzzyModeEnabled  json.RawMessage              `json:"fuzzyModeEnabled"`
		Insights          json.RawMessage              `json:"insights"`
		ResponsesUpstream []map[string]json.RawMessage `json:"responsesUpstream"`
		GeminiUpstream    []map[string]json.RawMessage `json:"geminiUpstream"`
		Settings          struct {
			ContentSafety json.RawMessage            `json:"contentSafety"`
			Network       map[string]json.RawMessage `json:"network"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rawJSON, &fields); err != nil {
		return false, fmt.Errorf("解析配置迁移字段失败: %w", err)
	}
	if len(fields.FuzzyModeEnabled) == 0 {
		candidate.FuzzyModeEnabled = true
		needSave = true
	}
	insightsChanged, err := applyInsightsDefaults(&candidate.Insights, fields.Insights)
	if err != nil {
		return false, err
	}
	needSave = needSave || insightsChanged
	for _, group := range []struct {
		upstreams []UpstreamConfig
		fields    []map[string]json.RawMessage
	}{
		{candidate.ResponsesUpstream, fields.ResponsesUpstream},
		{candidate.GeminiUpstream, fields.GeminiUpstream},
	} {
		for index := range group.upstreams {
			if index >= len(group.fields) {
				break
			}
			upstream := &group.upstreams[index]
			// 墓碑只保存身份字段，不能为其补入每次序列化都会丢弃的能力默认值。
			if GetChannelStatus(upstream) == ChannelStatusDeleted {
				continue
			}
			_, capabilityConfigured := group.fields[index]["visionCapable"]
			_, layerConfigured := group.fields[index]["visionLayerEnabled"]
			if !capabilityConfigured && !layerConfigured {
				upstream.VisionCapable = true
				upstream.VisionLayerEnabled = false
				upstream.VisionLayerChannelID = ""
				upstream.VisionLayerModel = ""
				needSave = true
			}
		}
	}
	if len(fields.Settings.ContentSafety) == 0 {
		candidate.Settings.ContentSafety = DefaultContentSafetyConfig()
		needSave = true
	} else if candidate.SchemaVersion == 0 && migrateContentSafetyConfig(&candidate.Settings.ContentSafety, fields.Settings.ContentSafety) {
		needSave = true
	}
	// 旧版代理地址非空即生效，仅在缺少开关时保持这个行为。
	if _, hasEnabled := fields.Settings.Network["upstreamProxyEnabled"]; candidate.SchemaVersion == 0 && !hasEnabled &&
		strings.TrimSpace(candidate.Settings.Network.UpstreamProxyURL) != "" {
		candidate.Settings.Network.UpstreamProxyEnabled = true
		needSave = true
	}

	for _, set := range candidate.channelSets() {
		normalized, changed, err := ensurePoolsAndAssignments(*set.pools, *set.upstreams)
		if err != nil {
			return false, fmt.Errorf("%s 分组配置无效: %w", set.name, err)
		}
		*set.pools = normalized
		needSave = needSave || changed
	}

	return needSave, nil
}

func migrateContentSafetyConfig(settings *ContentSafetyConfig, rawJSON []byte) bool {
	if settings == nil {
		return false
	}
	defaults := DefaultContentSafetyConfig()
	if isNullJSON(rawJSON) {
		*settings = defaults
		return true
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rawJSON, &raw); err != nil {
		return false
	}
	changed := false
	if rawSensitiveData, exists := raw["sensitiveData"]; !exists {
		settings.SensitiveData = defaults.SensitiveData
		changed = true
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawSensitiveData, &fields) == nil {
			if _, exists := fields["mode"]; !exists || strings.TrimSpace(settings.SensitiveData.Mode) == "" {
				settings.SensitiveData = defaults.SensitiveData
				changed = true
			}
		}
	}
	if _, exists := raw["sensitiveWord"]; !exists {
		settings.SensitiveWord = defaults.SensitiveWord
		changed = true
	}
	if rawInfo, exists := raw["sensitiveInfo"]; !exists {
		settings.SensitiveInfo = defaults.SensitiveInfo
		changed = true
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawInfo, &fields) == nil {
			if _, exists := fields["mode"]; !exists || strings.TrimSpace(settings.SensitiveInfo.Mode) == "" {
				settings.SensitiveInfo.Mode = defaults.SensitiveInfo.Mode
				changed = true
			}
			if _, exists := fields["ipMaskScope"]; !exists || strings.TrimSpace(settings.SensitiveInfo.IPMaskScope) == "" {
				settings.SensitiveInfo.IPMaskScope = defaults.SensitiveInfo.IPMaskScope
				changed = true
			}
		}
	}

	_, credentialExists := raw["credential"]
	if !credentialExists {
		settings.Credential = defaults.Credential
		changed = true
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw["credential"], &fields) == nil {
			if _, exists := fields["userInputMode"]; !exists || strings.TrimSpace(settings.Credential.UserInputMode) == "" {
				settings.Credential.UserInputMode = defaults.Credential.UserInputMode
				changed = true
			}
			if _, exists := fields["toolResultMode"]; !exists || strings.TrimSpace(settings.Credential.ToolResultMode) == "" {
				settings.Credential.ToolResultMode = defaults.Credential.ToolResultMode
				changed = true
			}
			if _, exists := fields["toolArgumentMode"]; !exists || strings.TrimSpace(settings.Credential.ToolArgumentMode) == "" {
				settings.Credential.ToolArgumentMode = defaults.Credential.ToolArgumentMode
				changed = true
			}
		}
	}

	legacyAPIKey := false
	legacySensitiveInfoEnabled := settings.SensitiveInfo.Enabled
	filteredInfoRules := make([]string, 0, len(settings.SensitiveInfo.EnabledRules))
	for _, rule := range settings.SensitiveInfo.EnabledRules {
		if rule == CredentialRuleAPIKey {
			legacyAPIKey = true
			changed = true
			continue
		}
		filteredInfoRules = append(filteredInfoRules, rule)
	}
	settings.SensitiveInfo.EnabledRules = filteredInfoRules
	if legacyAPIKey && len(filteredInfoRules) == 0 && settings.SensitiveInfo.Enabled {
		settings.SensitiveInfo.Enabled = false
		changed = true
	}
	if legacyAPIKey && !slices.Contains(settings.Credential.EnabledRules, CredentialRuleAPIKey) {
		settings.Credential.EnabledRules = append(settings.Credential.EnabledRules, CredentialRuleAPIKey)
		if !credentialExists {
			settings.Credential.Enabled = legacySensitiveInfoEnabled
			settings.Credential.UserInputMode = ContentSafetyModeMask
		}
	}

	if _, exists := raw["dangerousCmd"]; !exists {
		settings.DangerousCmd = defaults.DangerousCmd
		changed = true
	}
	// 旧配置的 dangerousCmd 没有 aiGate 子对象（Go 零值 WaitSeconds=0）：
	// 补默认等待秒数，保持"未启用但参数就绪"的形态。
	if settings.DangerousCmd.AIGate.WaitSeconds == 0 {
		settings.DangerousCmd.AIGate.WaitSeconds = defaults.DangerousCmd.AIGate.WaitSeconds
		changed = true
	}
	if settings.SensitiveWord.CustomWords == nil {
		settings.SensitiveWord.CustomWords = []string{}
		changed = true
	}
	if settings.SensitiveInfo.EnabledRules == nil {
		settings.SensitiveInfo.EnabledRules = []string{}
		changed = true
	}
	if settings.Credential.EnabledRules == nil {
		settings.Credential.EnabledRules = []string{}
		changed = true
	}
	if settings.DangerousCmd.EnabledRules == nil {
		settings.DangerousCmd.EnabledRules = []string{}
		changed = true
	}
	return changed
}

func isNullJSON(raw []byte) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// migrateOldFormatIn 在候选上迁移旧格式配置，返回是否有迁移。
func migrateOldFormatIn(candidate *Config) bool {
	changed := false
	for _, set := range candidate.channelSets() {
		current := 0
		switch set.kind {
		case "messages":
			current = candidate.CurrentUpstream
		case "responses":
			current = candidate.CurrentResponsesUpstream
		}
		changed = migrateUpstreamsList(*set.upstreams, current) || changed
	}
	return changed
}

func normalizeChannelListsIn(candidate *Config) bool {
	changed := false
	lists := upstreamLists(candidate)
	for _, upstreams := range lists {
		if candidate.SchemaVersion == 0 {
			changed = ensureUpstreamIDs(upstreams) || changed
		}
		changed = normalizeUpstreamPriorities(upstreams) || changed
	}
	return changed
}

// 配置属于封闭契约；拒绝未知字段，避免拼写错误在下一次保存时静默消失。
func decodeStrictConfigJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("配置必须且只能包含一个 JSON 对象")
	}
	return nil
}

// normalizeClientDisguiseIn 把旧版两个布尔开关迁移为按协议的单一身份配置。
// 已存在的 ClientDisguiseByProtocol 只补齐缺失协议，不覆盖用户显式选择。
func normalizeClientDisguiseIn(candidate *Config) bool {
	changed := false
	if candidate.ClientDisguiseByProtocol == nil {
		candidate.ClientDisguiseByProtocol = make(map[string]string, len(ClientDisguiseProtocols))
		changed = true
	}
	defaults := map[string]string{
		"messages":  ClientDisguiseOff,
		"responses": ClientDisguiseOff,
		"chat":      ClientDisguiseOff,
		"gemini":    ClientDisguiseOff,
	}
	if candidate.ClaudeCodeDisguiseEnabled {
		defaults["messages"] = ClientDisguiseClaudeCode
	}
	if candidate.CodexDisguiseEnabled {
		defaults["responses"] = ClientDisguiseCodex
	}
	for _, protocol := range ClientDisguiseProtocols {
		current := strings.TrimSpace(candidate.ClientDisguiseByProtocol[protocol])
		if IsClientDisguiseIdentity(current) {
			continue
		}
		if current != "" {
			changed = true
		}
		candidate.ClientDisguiseByProtocol[protocol] = defaults[protocol]
		changed = true
	}
	return changed
}

// migrateUpstreamsList 迁移单个渠道列表
func migrateUpstreamsList(upstreams []UpstreamConfig, currentIdx int) bool {
	if len(upstreams) == 0 {
		return false
	}

	// 检查是否已有 status 字段
	for _, up := range upstreams {
		if up.Status != "" {
			return false
		}
	}

	// 需要迁移
	if currentIdx < 0 || currentIdx >= len(upstreams) {
		currentIdx = 0
	}

	for i := range upstreams {
		if i == currentIdx {
			upstreams[i].Status = "active"
		} else {
			upstreams[i].Status = "disabled"
		}
	}

	return true
}

// validateChannelKeysIn 在候选上自检渠道密钥配置：
// 没有配置 API key 的渠道，即使状态为 active 也应暂停。
// 返回 true 表示有配置被修改，需要保存。
func validateChannelKeysIn(candidate *Config) bool {
	changed := false
	for _, set := range candidate.channelSets() {
		changed = validateUpstreamKeys(*set.upstreams, set.name) || changed
	}
	return changed
}

func validateUpstreamKeys(upstreams []UpstreamConfig, label string) bool {
	changed := false
	for index := range upstreams {
		upstream := &upstreams[index]
		if upstream.Status == ChannelStatusActive && len(upstream.APIKeys) == 0 {
			upstream.Status = ChannelStatusSuspended
			changed = true
			log.Printf("[Config-Validate] 警告: %s 渠道 [%d] %s 没有配置 API key，已自动暂停", label, index, upstream.Name)
		}
	}
	return changed
}

// ExportConfig 生成可替换配置文件的快照，不触发落盘、归一化或历史 Key 同步。
func (cm *ConfigManager) ExportConfig() ([]byte, error) {
	snapshot := cm.GetConfig()
	snapshot.CurrentUpstream, snapshot.CurrentResponsesUpstream = 0, 0
	clearRuntimePromotions(&snapshot)
	for _, set := range snapshot.channelSets() {
		for index := range *set.upstreams {
			(*set.upstreams)[index].retiredOptions = ""
		}
	}
	return json.MarshalIndent(snapshot, "", "  ")
}

// saveConfigLocked 提交配置变更（R3 唯一提交入口，调用方必须已持锁）。
// 顺序：序列化候选 → 备份旧文件 → 原子替换（提交点）→ 发布新快照。
//   - 提交点前失败：原文件保持原样，当前快照不变，返回普通错误（未提交）；
//   - 提交点后失败（目录同步等）：文件已是新内容，快照同样发布，
//     返回 *atomicfile.CommittedError（调用方不得按未提交重试）。
func (cm *ConfigManager) saveConfigLocked(config Config) error {
	return cm.saveConfigRevisionLocked(config, cm.persistedDigest)
}

func (cm *ConfigManager) saveConfigRevisionLocked(config Config, expectedDigest string) error {
	// SaveConfig 也可能传入当前快照；所有归一化仅作用于独立候选。
	config = cloneConfig(config)
	if config.SchemaVersion == 0 {
		// 兼容由旧版结构体创建的候选；磁盘配置的缺省值在加载入口处理。
		if config.Insights == (InsightsSettings{}) {
			config.Insights = DefaultInsightsSettings()
		}
		for _, set := range config.channelSets() {
			ensureUpstreamIDs(*set.upstreams)
		}
		config.SchemaVersion = currentConfigSchema
	}
	if err := materializeFreeChannels(&config); err != nil {
		return err
	}
	// 保存前把旧版布尔开关迁移为按协议的单一身份配置，保证落盘内容与运行时一致。
	normalizeClientDisguiseIn(&config)
	if err := validateConfig(&config); err != nil {
		return err
	}
	// 清理已废弃字段，确保不会被序列化到 JSON
	config.CurrentUpstream = 0
	config.CurrentResponsesUpstream = 0

	// 先以配置原子替换提交完整待同步快照，再更新数据库；不在提交前修改数据库。
	// 前次同步失败时，候选仍包含完整历史 Key，可与本次修改一起恢复。
	stripHistoricalKeys := cm.historicalKeysReady && cm.historicalKeyStore != nil
	if stripHistoricalKeys && (config.HistoricalKeysPending || historicalKeysChanged(cm.config, config)) {
		config.HistoricalKeysPending = true
	}
	persisted := cloneConfig(config)
	clearRuntimePromotions(&persisted)
	if stripHistoricalKeys && !config.HistoricalKeysPending {
		clearHistoricalKeys(&persisted)
	}

	data, err := json.MarshalIndent(persisted, "", "  ")
	if err != nil {
		return err
	}

	// 备份旧文件（备份失败按未提交处理，不写新内容）
	if err := cm.checkDiskRevisionLocked(expectedDigest); err != nil {
		return err
	}
	if err := cm.backupConfig(); err != nil {
		return fmt.Errorf("备份当前配置失败: %w", err)
	}

	// 原子替换（唯一提交点）
	if err := cm.checkDiskRevisionLocked(expectedDigest); err != nil {
		return err
	}
	err = atomicfile.Write(cm.configFile, data, atomicfile.Options{
		TempPrefix: ".config-",
		Mode:       0600, // 配置含密钥，限制文件权限。
	})
	if err == nil || atomicfile.IsCommitted(err) {
		cm.publishConfigLocked(config)
		cm.persistedDigest = configDigest(data)
		if stripHistoricalKeys && config.HistoricalKeysPending {
			if syncErr := cm.finishHistoricalKeysLocked(); syncErr != nil {
				return errors.Join(err, &atomicfile.CommittedError{Phase: "historical_keys", Err: syncErr})
			}
		}
	}
	return err
}

// 外部编辑不受进程锁约束，发现磁盘已变化时拒绝用旧快照覆盖。
// 检查与替换之间仍依赖外部写入者协作，不能视作文件系统级 CAS。
func (cm *ConfigManager) checkDiskRevisionLocked(expectedDigest string) error {
	data, err := os.ReadFile(cm.configFile)
	if errors.Is(err, os.ErrNotExist) {
		if expectedDigest == "" {
			return nil
		}
		return fmt.Errorf("配置文件已被移走或删除: %w", ErrConfigConflict)
	}
	if err != nil {
		return fmt.Errorf("核对配置文件版本失败: %w", err)
	}
	if configDigest(data) != expectedDigest {
		return fmt.Errorf("磁盘配置已变化，请等待重载并刷新后重试: %w", ErrConfigConflict)
	}
	return nil
}

// SaveConfig 保存配置
func (cm *ConfigManager) SaveConfig() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.saveConfigLocked(cm.config)
}

// backupConfig 备份配置。失败显式返回（提交前失败语义），
// 不再静默吞掉——备份失败时中止本次写入。
func (cm *ConfigManager) backupConfig() error {
	if _, err := os.Stat(cm.configFile); os.IsNotExist(err) {
		return nil
	}

	backupDir := filepath.Join(filepath.Dir(cm.configFile), "backups")
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return fmt.Errorf("创建备份目录失败: %w", err)
	}

	// 读取当前配置
	data, err := os.ReadFile(cm.configFile)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	// 创建备份文件
	timestamp := time.Now().Format("2006-01-02T15-04-05.000000000")
	backup, err := os.CreateTemp(backupDir, "config-"+timestamp+"-*.json")
	if err != nil {
		return fmt.Errorf("创建配置备份失败: %w", err)
	}
	_, writeErr := backup.Write(data)
	if err := errors.Join(writeErr, backup.Close()); err != nil {
		return fmt.Errorf("写入备份文件失败: %w", err)
	}

	// 清理旧备份
	return cm.cleanupOldBackups(backupDir)
}

// cleanupOldBackups 清理旧备份
func (cm *ConfigManager) cleanupOldBackups(backupDir string) error {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return fmt.Errorf("读取配置备份目录失败: %w", err)
	}

	backups := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "config-") && strings.HasSuffix(entry.Name(), ".json") {
			backups = append(backups, entry.Name())
		}
	}

	// 删除最旧的备份
	for _, name := range backups[:max(0, len(backups)-maxBackups)] {
		if err := os.Remove(filepath.Join(backupDir, name)); err != nil {
			return fmt.Errorf("清理旧配置备份失败: %w", err)
		}
	}
	return nil
}

// watcherTargetPath 目标配置文件的规范化绝对路径（事件过滤基准）。
func (cm *ConfigManager) watcherTargetPath() string {
	abs, err := filepath.Abs(cm.configFile)
	if err != nil {
		return filepath.Clean(cm.configFile)
	}
	return filepath.Clean(abs)
}

// isRelevantWatcherEvent 判断事件是否指向目标配置文件：
// 按规范化后的路径比较（Windows 大小写不敏感），忽略临时文件与备份。
// 原子替换会以 Create + Rename 组合出现，外部编辑器以 Write/Create 出现，
// 短暂删除以 Remove 出现（后续文件恢复时 Create 再触发）。
func (cm *ConfigManager) isRelevantWatcherEvent(eventPath string) bool {
	abs, err := filepath.Abs(eventPath)
	if err != nil {
		abs = eventPath
	}
	abs = filepath.Clean(abs)
	target := cm.watcherTargetPath()
	if abs == target || runtime.GOOS == "windows" && strings.EqualFold(abs, target) {
		return true
	}
	return false
}

// startWatcher 监听配置所在目录（而非目标文件本身——原子替换会改变文件
// 对象，监听文件的句柄会失效），按目标路径过滤事件，合并短时间事件后重载。
func (cm *ConfigManager) startWatcher() error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	cm.watcher = watcher

	if err := watcher.Add(filepath.Dir(cm.watcherTargetPath())); err != nil {
		_ = watcher.Close()
		cm.watcher = nil
		return err
	}

	cm.workers.Add(1)
	go cm.watchLoop()
	return nil
}

// watchLoop 是 watcher 事件主循环：事件合并（防抖）后重载目标文件。
func (cm *ConfigManager) watchLoop() {
	defer cm.workers.Done()
	var debounce *time.Timer
	var debounceC <-chan time.Time
	events, watcherErrors := cm.watcher.Events, cm.watcher.Errors
	resync := time.NewTicker(time.Minute)
	defer resync.Stop()
	reload := func() {
		if err := cm.reloadFromDisk(); err != nil {
			log.Printf("[Config-Watcher] 警告: 配置重载失败: %v", err)
		}
	}
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()

	for {
		select {
		case <-cm.stopChan:
			return
		case <-debounceC:
			debounceC = nil
			// 防抖重载归 watcher 自己执行，Close 能等待它完成，不遗留 AfterFunc 回调。
			log.Printf("[Config-Watcher] 检测到配置文件变化，重载配置...")
			reload()
		case <-resync.C:
			reload()
		case event, ok := <-events:
			if !ok {
				events = nil
				reload()
				continue
			}
			// 只关心目标文件的变化（Write/Create/Rename/Remove）。
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			if !cm.isRelevantWatcherEvent(event.Name) {
				continue
			}
			// 首个事件启动固定合并窗口，持续写入不会无限推迟重载。
			if debounceC != nil {
				continue
			}
			if debounce == nil {
				debounce = time.NewTimer(reloadDebounce)
			} else {
				debounce.Reset(reloadDebounce)
			}
			debounceC = debounce.C
		case err, ok := <-watcherErrors:
			if !ok {
				watcherErrors = nil
				continue
			}
			log.Printf("[Config-Watcher] 警告: 文件监听错误: %v", err)
			reload()
		}
	}
}

// Close 关闭 ConfigManager 并释放资源（幂等，可安全多次调用）。
// watcher 与生命周期工作先于下游资源退出。
func (cm *ConfigManager) Close() error {
	cm.closeOnce.Do(func() {
		// 通知所有 goroutine 停止
		if cm.stopChan != nil {
			close(cm.stopChan)
		}

		// 关闭文件监听器
		if cm.watcher != nil {
			cm.closeErr = cm.watcher.Close()
		}
		cm.workers.Wait()
	})
	return cm.closeErr
}
