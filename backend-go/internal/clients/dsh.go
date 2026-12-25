package clients

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/protocol/codec"
)

var dshSettingsMu sync.Mutex

// DSHModel 表示 llm-pi-ai 下某个 provider 的一个模型条目。
type DSHModel struct {
	ID               string      `yaml:"id"               json:"id"`
	Name             string      `yaml:"name,omitempty"    json:"name,omitempty"`
	Input            []string    `yaml:"input,omitempty"   json:"input,omitempty"`
	ReasoningEfforts interface{} `yaml:"reasoningEfforts,omitempty" json:"reasoningEfforts,omitempty"`
	ContextWindow    *int        `yaml:"contextWindow,omitempty" json:"contextWindow,omitempty"`
	MaxTokens        *int        `yaml:"maxTokens,omitempty" json:"maxTokens,omitempty"`
}

// DSHProvider 表示 llm-pi-ai.providers 下一个路由的配置。
type DSHProvider struct {
	APIKeyEnv   string     `yaml:"apiKeyEnv,omitempty"  json:"apiKeyEnv,omitempty"`
	API         string     `yaml:"api,omitempty"        json:"api,omitempty"`
	BaseURL     string     `yaml:"baseURL,omitempty"    json:"baseURL,omitempty"`
	DisplayName string     `yaml:"displayName,omitempty" json:"displayName,omitempty"`
	Models      []DSHModel `yaml:"models,omitempty"     json:"models,omitempty"`
}

// DSHDefaultModel 对应 settings.yaml 顶层 agent-default-model 字段。
type DSHDefaultModel struct {
	Provider string `yaml:"provider" json:"provider"`
	Model    string `yaml:"model"    json:"model"`
}

// DSHSettingsResponse 是 GET /settings/dsh 的响应。
type DSHSettingsResponse struct {
	Revision        string                         `json:"revision"`
	DSHHome         string                         `json:"dshHome"`
	Path            string                         `json:"path"`
	CredentialsPath string                         `json:"credentialsPath"`
	Exists          bool                           `json:"exists"`
	Writable        bool                           `json:"writable"`
	Providers       map[string]DSHProvider         `json:"providers"`
	ProviderKeys    []string                       `json:"providerKeys"` // 有序列表，保持文件顺序
	Credentials     map[string]DSHCredentialStatus `json:"credentials"`  // 按 provider key 返回脱敏状态
	DefaultModel    *DSHDefaultModel               `json:"defaultModel"`
	Theme           string                         `json:"theme"`
}

// SaveDSHSettingsRequest 是 PUT /settings/dsh 的请求体。
type SaveDSHSettingsRequest struct {
	Revision          string                         `json:"revision"`
	Providers         map[string]DSHProvider         `json:"providers"`
	ProviderKeys      []string                       `json:"providerKeys"` // 可选；为空时用 map 随机序
	DefaultModel      *DSHDefaultModel               `json:"defaultModel"`
	CredentialUpdates map[string]DSHCredentialUpdate `json:"credentialUpdates,omitempty"` // 按 provider key 的 keep/replace/remove
}

// 路径解析

func resolveDSHHome() string {
	if dir, err := agentpaths.Root("dsh"); err == nil {
		return dir
	}
	return filepath.Join(os.TempDir(), ".dsh")
}

func resolveDSHSettingsPath() string {
	return filepath.Join(resolveDSHHome(), "settings.yaml")
}

// 读取

// readDSHSettingsFile 读取 DSH settings.yaml，返回根 map 和原始字节。
// 如果文件不存在，返回空 map（不报错）。
func readDSHSettingsFile(path string) (map[string]interface{}, []byte, bool, error) {
	raw, err := filetxn.Read(path)
	if err != nil {
		return nil, nil, false, err
	}
	if raw == nil {
		return make(map[string]interface{}), nil, false, nil
	}
	var root map[string]interface{}
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, raw, true, fmt.Errorf("解析 YAML 失败: %w", err)
	}
	if root == nil {
		return nil, raw, true, fmt.Errorf("DSH 配置根节点必须是对象")
	}
	if err := validateDSHShape(root); err != nil {
		return nil, raw, true, err
	}
	return root, raw, true, nil
}

// extractDSHProviders 从根 map 中提取 llm-pi-ai.providers 部分。
func extractDSHProviders(root map[string]interface{}) map[string]DSHProvider {
	providers := make(map[string]DSHProvider)

	provMap := objectValue(objectValue(root["llm-pi-ai"])["providers"])
	for k, v := range provMap {
		providers[k] = mapToDSHProvider(v.(map[string]interface{}))
	}
	return providers
}

func mapToDSHProvider(m map[string]interface{}) DSHProvider {
	p := DSHProvider{
		APIKeyEnv:   strings.TrimSpace(codec.StringValue(m["apiKeyEnv"])),
		API:         codec.StringValue(m["api"]),
		BaseURL:     codec.StringValue(m["baseURL"]),
		DisplayName: codec.StringValue(m["displayName"]),
	}
	if models, ok := m["models"].([]interface{}); ok {
		for _, mi := range models {
			p.Models = append(p.Models, mapToDSHModel(mi.(map[string]interface{})))
		}
	}
	return p
}

func mapToDSHModel(m map[string]interface{}) DSHModel {
	model := DSHModel{
		ID:               codec.StringValue(m["id"]),
		Name:             codec.StringValue(m["name"]),
		ReasoningEfforts: m["reasoningEfforts"],
	}
	if v, ok := m["input"].([]interface{}); ok {
		for _, item := range v {
			model.Input = append(model.Input, item.(string))
		}
	}
	if n, ok := m["contextWindow"].(int); ok {
		model.ContextWindow = &n
	}
	if n, ok := m["maxTokens"].(int); ok {
		model.MaxTokens = &n
	}
	return model
}

// extractDSHDefaultModel 从根 map 中提取 agent-default-model。
func extractDSHDefaultModel(root map[string]interface{}) *DSHDefaultModel {
	dm, ok := root["agent-default-model"].(map[string]interface{})
	if !ok {
		return nil
	}
	result := &DSHDefaultModel{
		Provider: codec.StringValue(dm["provider"]),
		Model:    codec.StringValue(dm["model"]),
	}
	if result.Provider == "" && result.Model == "" {
		return nil
	}
	return result
}

// extractDSHTheme 提取 ui-theme.preference。
func extractDSHTheme(root map[string]interface{}) string {
	return codec.StringValue(objectValue(root["ui-theme"])["preference"])
}

// orderedDSHProviderKeys 统一 provider 列表顺序：requested 里实际存在的 key 优先
// 按传入顺序保留，其余按字母序补齐。requested 为 nil/空或含脏 key 时依然稳定，
// 且返回值永不为 nil（空 providers 返回空 slice），这样 json.Marshal 会序列化成
// "providerKeys":[] 而不是 "null"——否则前端 [...providerKeys] 会抛
// "undefined is not iterable"（见 DshView.vue 的 providerKeys 读取）。
// 读取（GetDSHSettings）与保存（SaveDSHSettings）共用这一条顺序规则。
func orderedDSHProviderKeys(requested []string, providers map[string]DSHProvider) []string {
	if len(providers) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(requested))
	keys := []string{}
	for _, k := range requested {
		if _, ok := providers[k]; ok && !seen[k] {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	fallback := make([]string, 0, len(providers)-len(keys))
	for k := range providers {
		if !seen[k] {
			fallback = append(fallback, k)
		}
	}
	sort.Strings(fallback)
	keys = append(keys, fallback...)
	return keys
}

// GetDSHSettings 返回 DSH settings.yaml 的解析视图。
func GetDSHSettings() (DSHSettingsResponse, error) {
	dshSettingsMu.Lock()
	defer dshSettingsMu.Unlock()

	path := resolveDSHSettingsPath()
	root, settingsRaw, exists, err := readDSHSettingsFile(path)
	if err != nil {
		return DSHSettingsResponse{}, fmt.Errorf("读取 DSH 配置失败: %w", err)
	}
	providers := extractDSHProviders(root)
	orderedKeys, err := parseDSHProviderKeysOrdered(settingsRaw)
	if err != nil {
		return DSHSettingsResponse{}, err
	}
	providerKeys := orderedDSHProviderKeys(orderedKeys, providers)
	credentialsPath := resolveDSHCredentialsPath()
	credentialsRaw, err := filetxn.Read(credentialsPath)
	if err != nil {
		return DSHSettingsResponse{}, clientFileError(err)
	}
	credentialDocument, _, err := parseDSHCredentialsDocument(credentialsRaw)
	if err != nil {
		return DSHSettingsResponse{}, err
	}
	credentials := dshCredentialStatuses(credentialDocument, providers, checkDSHWritable(credentialsPath))
	return DSHSettingsResponse{
		Revision:        filetxn.RevisionSet(settingsRaw, credentialsRaw),
		DSHHome:         resolveDSHHome(),
		Path:            path,
		CredentialsPath: credentialsPath,
		Exists:          exists,
		Writable:        checkDSHWritable(path),
		Providers:       providers,
		ProviderKeys:    providerKeys,
		Credentials:     credentials,
		DefaultModel:    extractDSHDefaultModel(root),
		Theme:           extractDSHTheme(root),
	}, nil
}

func parseDSHProviderKeysOrdered(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var node yaml.Node
	if err := yaml.Unmarshal(raw, &node); err != nil {
		return nil, fmt.Errorf("解析 DSH 提供商顺序失败: %w", err)
	}
	root := mappingNode(&node)
	if root == nil {
		return nil, nil
	}
	piAINode := nodeValue(root, "llm-pi-ai")
	if piAINode == nil {
		return nil, nil
	}
	providersNode := nodeValue(piAINode, "providers")
	if providersNode == nil || providersNode.Kind != yaml.MappingNode {
		return nil, nil
	}
	keys := []string{}
	for i := 0; i+1 < len(providersNode.Content); i += 2 {
		if providersNode.Content[i].Kind == yaml.ScalarNode {
			keys = append(keys, providersNode.Content[i].Value)
		}
	}
	return keys, nil
}

// mappingNode 取 DocumentNode 的第一个 MappingNode 子节点。
func mappingNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return n.Content[0]
	}
	if n.Kind == yaml.MappingNode {
		return n
	}
	return nil
}

// nodeValue 在 MappingNode 中按键名取值节点。
func nodeValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// checkDSHWritable 检查 DSH home 目录是否可写（尝试创建并清理临时文件）。
func checkDSHWritable(path string) bool {
	dir := filepath.Dir(path)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	createErr, cleanupErr := filetxn.ProbeDirWritable(dir, ".dsh-writable-test-*")
	return createErr == nil && cleanupErr == nil
}

// 保存

// SaveDSHSettings 更新 DSH settings.yaml 中的 llm-pi-ai 和 agent-default-model 部分，
// 保留其他顶层字段不变。
func SaveDSHSettings(req SaveDSHSettingsRequest) (string, string, error) {
	if err := validateDSHSettings(req); err != nil {
		return "", "", invalidClientInput(err)
	}
	return saveDSHConfiguration(req)
}

// marshalDSHYAML 将 root map 序列化为 YAML 字节，同时保证 llm-pi-ai.providers
// 下的 key 顺序与 providerKeys 一致（如果提供）。
func marshalDSHYAML(root map[string]interface{}, providerKeys []string, providers map[string]DSHProvider) ([]byte, error) {
	var node yaml.Node
	if err := node.Encode(root); err != nil {
		return nil, fmt.Errorf("序列化 DSH 配置失败: %w", err)
	}
	reorderYAMLMapping(&node, []string{"ui-onboarding", "llm-pi-ai", "llm-deepseek", "agent-default-model", "ui-theme"})
	if piAI := nodeValue(&node, "llm-pi-ai"); piAI != nil {
		reorderYAMLMapping(piAI, []string{"apiKeyEnv", "api", "baseURL", "displayName", "models", "providers"})
		if entries := nodeValue(piAI, "providers"); entries != nil {
			reorderYAMLMapping(entries, orderedDSHProviderKeys(providerKeys, providers))
		}
	}
	var buffer strings.Builder
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(&node); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return []byte(buffer.String()), nil
}

func reorderYAMLMapping(node *yaml.Node, keys []string) {
	if node.Kind != yaml.MappingNode {
		return
	}
	ordered := make([]*yaml.Node, 0, len(node.Content))
	seen := make(map[string]bool)
	for _, key := range keys {
		for index := 0; index+1 < len(node.Content); index += 2 {
			if node.Content[index].Value == key && !seen[key] {
				ordered = append(ordered, node.Content[index:index+2]...)
				seen[key] = true
			}
		}
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if !seen[node.Content[index].Value] {
			ordered = append(ordered, node.Content[index:index+2]...)
		}
	}
	node.Content = ordered
}

// saveDSHConfiguration 在应用服务内准备完整变更，再按凭据、配置、旧凭据清理的顺序发布。
func saveDSHConfiguration(req SaveDSHSettingsRequest) (string, string, error) {
	dshSettingsMu.Lock()
	defer dshSettingsMu.Unlock()
	path, credentialsPath := resolveDSHSettingsPath(), resolveDSHCredentialsPath()
	if req.Revision == "" {
		return path, credentialsPath, filetxn.ErrRevisionRequired
	}
	root, previous, _, err := readDSHSettingsFile(path)
	if err != nil {
		return path, credentialsPath, err
	}
	credentialsRaw, err := filetxn.Read(credentialsPath)
	if err != nil {
		return path, credentialsPath, err
	}
	if req.Revision != filetxn.RevisionSet(previous, credentialsRaw) {
		return path, credentialsPath, filetxn.ErrConflict
	}
	prepared, cleaned, err := prepareDSHCredentials(credentialsRaw, &req)
	if err != nil {
		return path, credentialsPath, err
	}
	piAI := objectValue(root["llm-pi-ai"])
	piAI["providers"] = mergeDSHProviders(objectValue(piAI["providers"]), req.Providers)
	root["llm-pi-ai"] = piAI
	if req.DefaultModel == nil {
		delete(root, "agent-default-model")
	} else {
		defaultModel := copyObject(objectValue(root["agent-default-model"]))
		defaultModel["provider"], defaultModel["model"] = req.DefaultModel.Provider, req.DefaultModel.Model
		root["agent-default-model"] = defaultModel
	}
	data, err := marshalDSHYAML(root, req.ProviderKeys, req.Providers)
	if err != nil {
		return path, credentialsPath, err
	}
	var changes []filetxn.Change
	if prepared != nil {
		changes = append(changes, filetxn.Change{Path: credentialsPath, Previous: credentialsRaw, Next: prepared, NoBackup: true})
	}
	changes = append(changes, filetxn.Change{Path: path, Previous: previous, Next: data})
	if err := filetxn.Commit(changes...); err != nil {
		return path, credentialsPath, err
	}
	if cleaned != nil {
		beforeCleanup := credentialsRaw
		if prepared != nil {
			beforeCleanup = prepared
		}
		if err := filetxn.Replace(credentialsPath, beforeCleanup, cleaned, "", 0600); err != nil {
			return path, credentialsPath, &filetxn.CommitError{Files: []string{path}, Err: err}
		}
	}
	return path, credentialsPath, nil
}

func validateDSHSettings(req SaveDSHSettingsRequest) error {
	if req.Providers == nil {
		return fmt.Errorf("必须提交完整 providers 对象")
	}
	for name, provider := range req.Providers {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("provider 标识不能为空")
		}
		if !slices.Contains([]string{"", "openai-completions", "openai-responses", "anthropic-messages", "google-generative-ai", "gemini-generate-content"}, provider.API) {
			return fmt.Errorf("provider %s 的协议无效", name)
		}
		if provider.BaseURL != "" {
			parsed, err := url.Parse(provider.BaseURL)
			if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return fmt.Errorf("provider %s 的 URL 无效", name)
			}
		}
		models := make(map[string]bool)
		for _, model := range provider.Models {
			if strings.TrimSpace(model.ID) == "" || models[model.ID] {
				return fmt.Errorf("provider %s 的模型 ID 为空或重复", name)
			}
			models[model.ID] = true
			if model.ContextWindow != nil && *model.ContextWindow <= 0 || model.MaxTokens != nil && *model.MaxTokens <= 0 {
				return fmt.Errorf("模型 %s 的容量必须为正数", model.ID)
			}
			for _, input := range model.Input {
				if input != "text" && input != "image" {
					return fmt.Errorf("模型 %s 的输入类型无效", model.ID)
				}
			}
		}
	}
	if req.DefaultModel != nil {
		provider, exists := req.Providers[req.DefaultModel.Provider]
		if !exists || !slices.ContainsFunc(provider.Models, func(model DSHModel) bool { return model.ID == req.DefaultModel.Model }) {
			return fmt.Errorf("默认模型必须引用本次配置中的 provider 和模型")
		}
	}
	return validateDSHCredentialUpdates(req.CredentialUpdates, req.Providers)
}

// mergeDSHProviders 仅修改编辑器拥有的字段，扩展字段由磁盘原对象保留。
func mergeDSHProviders(previous map[string]interface{}, next map[string]DSHProvider) map[string]interface{} {
	result := make(map[string]interface{}, len(next))
	for name, provider := range next {
		old := copyObject(objectValue(previous[name]))
		oldModels := make(map[string]map[string]interface{})
		if rows, ok := old["models"].([]interface{}); ok {
			for _, row := range rows {
				model := row.(map[string]interface{})
				if id, ok := model["id"].(string); ok {
					oldModels[id] = model
				}
			}
		}
		setDSHText(old, "apiKeyEnv", strings.TrimSpace(provider.APIKeyEnv))
		setDSHText(old, "api", provider.API)
		setDSHText(old, "baseURL", provider.BaseURL)
		setDSHText(old, "displayName", provider.DisplayName)
		models := make([]interface{}, 0, len(provider.Models))
		for _, model := range provider.Models {
			merged := copyObject(oldModels[model.ID])
			merged["id"] = model.ID
			setDSHText(merged, "name", model.Name)
			setDSHField(merged, "input", model.Input, len(model.Input) != 0)
			setDSHField(merged, "reasoningEfforts", model.ReasoningEfforts, model.ReasoningEfforts != nil)
			setDSHField(merged, "contextWindow", model.ContextWindow, model.ContextWindow != nil)
			setDSHField(merged, "maxTokens", model.MaxTokens, model.MaxTokens != nil)
			models = append(models, merged)
		}
		old["models"] = models
		result[name] = old
	}
	return result
}

func setDSHText(object map[string]any, key, value string) {
	setDSHField(object, key, value, value != "")
}

func setDSHField(object map[string]any, key string, value any, set bool) {
	if set {
		object[key] = value
	} else {
		delete(object, key)
	}
}

// prepareDSHCredentials 使用新引用发布替换值，旧 settings 在提交前仍读到原凭据。
// 删除只清理本次显式解除且不再被任何 provider 引用的值。
func prepareDSHCredentials(raw []byte, req *SaveDSHSettingsRequest) (prepared, cleaned []byte, err error) {
	if len(req.CredentialUpdates) == 0 {
		return nil, nil, nil
	}
	document, _, err := parseDSHCredentialsDocument(raw)
	if err != nil {
		return nil, nil, err
	}
	refs := nodeValue(mappingNode(document), "refs")
	remove := make(map[string]bool)
	changed := false
	for name, update := range req.CredentialUpdates {
		provider := req.Providers[name]
		switch update.Action {
		case dshCredentialActionReplace:
			remove[provider.APIKeyEnv] = true
			provider.APIKeyEnv = "API_PROXY_" + strings.ReplaceAll(uuid.NewString(), "-", "")
			setDSHCredentialValue(refs, provider.APIKeyEnv, strings.TrimSpace(update.APIKey))
			changed = true
		case dshCredentialActionRemove:
			remove[provider.APIKeyEnv] = true
			provider.APIKeyEnv = ""
		}
		req.Providers[name] = provider
	}
	if changed {
		prepared, err = marshalDSHCredentialsDocument(document)
		if err != nil {
			return nil, nil, err
		}
	}
	for _, provider := range req.Providers {
		delete(remove, provider.APIKeyEnv)
	}
	deleted := false
	for reference := range remove {
		deleted = deleteDSHCredentialValue(refs, reference) || deleted
	}
	if deleted {
		cleaned, err = marshalDSHCredentialsDocument(document)
	}
	return prepared, cleaned, err
}
