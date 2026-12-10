package clients

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
)

const openCodeSchemaURL = "https://opencode.ai/config.json"

// OpenCode 配置代际。V2 使用 providers/package/settings 与 mcp.servers，
// V1 使用 provider/npm/options 与 mcp 顶层条目；读取兼容两代，写入格式跟随已安装主版本。
const (
	openCodeFormatV1 = "v1"
	openCodeFormatV2 = "v2"
)

var openCodeConfigMu sync.Mutex

type OpenCodeConfigResponse struct {
	Path        string                 `json:"path"`
	Exists      bool                   `json:"exists"`
	JSONC       bool                   `json:"jsonc"`
	Format      string                 `json:"format"`
	WriteFormat string                 `json:"writeFormat"`
	Model       string                 `json:"model"`
	SmallModel  string                 `json:"smallModel"`
	Providers   []OpenCodeProviderView `json:"providers"`
	Revision    string                 `json:"revision"`
}

type OpenCodeProviderView struct {
	ID            string                 `json:"id"`
	Name          string                 `json:"name"`
	Protocol      string                 `json:"protocol"`
	NPM           string                 `json:"npm"`
	BaseURL       string                 `json:"baseUrl"`
	APIKeyMasked  string                 `json:"apiKeyMasked"`
	APIKeyPresent bool                   `json:"apiKeyPresent"`
	Headers       map[string]string      `json:"headers"`
	Options       map[string]interface{} `json:"options"`
	Models        []OpenCodeModelView    `json:"models"`
}

// 读写共享模型字段；响应只包含模型选项，不包含提供商凭据。
type OpenCodeModelView = SaveOpenCodeModel
type OpenCodeVariantView = SaveOpenCodeVariant

type SaveOpenCodeConfigRequest struct {
	Providers []SaveOpenCodeProvider `json:"providers" binding:"required"`
	Revision  *string                `json:"revision"`
}

type SaveOpenCodeProvider struct {
	ID           string                 `json:"id" binding:"required"`
	Name         string                 `json:"name"`
	Protocol     string                 `json:"protocol" binding:"required"`
	NPM          string                 `json:"npm"`
	BaseURL      string                 `json:"baseUrl"`
	APIKeyAction string                 `json:"apiKeyAction"`
	APIKey       string                 `json:"apiKey"`
	Headers      map[string]string      `json:"headers"`
	Options      map[string]interface{} `json:"options"`
	Models       []SaveOpenCodeModel    `json:"models"`
}

type SaveOpenCodeModel struct {
	Key                    string                         `json:"key" binding:"required"`
	APIModelID             string                         `json:"apiModelId"`
	Name                   string                         `json:"name"`
	ContextLimit           int                            `json:"contextLimit"`
	InputLimit             int                            `json:"inputLimit"`
	OutputLimit            int                            `json:"outputLimit"`
	DefaultReasoningEffort string                         `json:"defaultReasoningEffort"`
	Options                map[string]interface{}         `json:"options"`
	Variants               map[string]SaveOpenCodeVariant `json:"variants"`
}

type SaveOpenCodeVariant struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

// GetOpenCodeConfig 读取全局配置，只返回脱敏后的密钥信息。
func GetOpenCodeConfig() (OpenCodeConfigResponse, error) {
	openCodeConfigMu.Lock()
	defer openCodeConfigMu.Unlock()

	path := resolveOpenCodeConfigPath()
	root, raw, err := readOpenCodeConfig(path)
	if err != nil {
		return OpenCodeConfigResponse{}, fmt.Errorf("读取 OpenCode 配置失败: %w", err)
	}
	format := openCodeConfigFormat(root)
	return OpenCodeConfigResponse{
		Path:        path,
		Exists:      raw != nil,
		JSONC:       isJSONC(raw),
		Format:      format,
		WriteFormat: openCodeTargetFormat(format),
		Model:       codec.StringValue(root["model"]),
		SmallModel:  codec.StringValue(root["small_model"]),
		Providers:   openCodeProviderViews(root, format),
		Revision:    sha256HexOrEmpty(raw),
	}, nil
}

// openCodeConfigFormat 识别配置代际。V2 原生字段优先；无标记的新文件按 V2 写入。
func openCodeConfigFormat(root map[string]interface{}) string {
	if _, exists := root["providers"].(map[string]interface{}); exists {
		return openCodeFormatV2
	}
	if _, exists := root["provider"].(map[string]interface{}); exists {
		return openCodeFormatV1
	}
	return openCodeFormatV2
}

type openCodeFields struct {
	providers, sdk, options string
	v2                      bool
}

func openCodeProviderFields(format string) openCodeFields {
	if format == openCodeFormatV1 {
		return openCodeFields{providers: "provider", sdk: "npm", options: "options"}
	}
	return openCodeFields{providers: "providers", sdk: "package", options: "settings", v2: true}
}

func (f openCodeFields) headers(provider, options map[string]interface{}) map[string]interface{} {
	if f.v2 {
		return provider
	}
	return options
}

// openCodeVersionCacheTTL 本地版本探测缓存；配置页加载/保存会各自读取格式，
// 短时间内不必重复启动 CLI 子进程。
const openCodeVersionCacheTTL = time.Minute

var openCodeVersionCache struct {
	mu      sync.Mutex
	version string
	errMsg  string
	at      time.Time
	ok      bool
}

func probeOpenCodeLocalVersion() (string, string) {
	openCodeVersionCache.mu.Lock()
	defer openCodeVersionCache.mu.Unlock()
	if openCodeVersionCache.ok && time.Since(openCodeVersionCache.at) < openCodeVersionCacheTTL {
		return openCodeVersionCache.version, openCodeVersionCache.errMsg
	}
	version, errMsg := toolVersionProbeLocal(context.Background(), "opencode")
	openCodeVersionCache.version = version
	openCodeVersionCache.errMsg = errMsg
	openCodeVersionCache.at = time.Now()
	openCodeVersionCache.ok = true
	return version, errMsg
}

// openCodeTargetFormat 按已安装的 OpenCode 主版本决定写入格式：
// 2.x 及以上写 V2，1.x 写 V1；未安装默认 V2；探测失败时沿用文件现有格式。
func openCodeTargetFormat(fileFormat string) string {
	version, errMsg := probeOpenCodeLocalVersion()
	if version == "" {
		if errMsg != "" {
			return fileFormat
		}
		return openCodeFormatV2
	}
	major, err := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if err != nil {
		return fileFormat
	}
	if major >= 2 {
		return openCodeFormatV2
	}
	return openCodeFormatV1
}

// SaveOpenCodeConfig 只更新 provider 配置，保留已有全局默认模型。
func SaveOpenCodeConfig(req SaveOpenCodeConfigRequest) (string, string, error) {
	if err := validateOpenCodeRequest(req); err != nil {
		return "", "", invalidClientInput(err)
	}
	return saveOpenCodeConfiguration(req)
}

func validateOpenCodeRequest(req SaveOpenCodeConfigRequest) error {
	providerIDs := make(map[string]struct{}, len(req.Providers))
	for _, provider := range req.Providers {
		provider.ID = strings.TrimSpace(provider.ID)
		if provider.ID == "" {
			return errors.New("提供商标识不能为空")
		}
		if _, exists := providerIDs[provider.ID]; exists {
			return fmt.Errorf("提供商标识重复: %s", provider.ID)
		}
		providerIDs[provider.ID] = struct{}{}
		if !isOpenCodeProtocol(provider.Protocol) {
			return fmt.Errorf("提供商 %s 的协议无效", provider.ID)
		}
		if provider.Protocol == "custom" && strings.TrimSpace(provider.NPM) == "" {
			return fmt.Errorf("提供商 %s 的自定义 SDK 包不能为空", provider.ID)
		}
		if provider.APIKeyAction != "" && provider.APIKeyAction != "keep" && provider.APIKeyAction != "replace" && provider.APIKeyAction != "remove" {
			return fmt.Errorf("提供商 %s 的密钥操作无效", provider.ID)
		}
		modelKeys := make(map[string]struct{}, len(provider.Models))
		for _, model := range provider.Models {
			model.Key = strings.TrimSpace(model.Key)
			if model.Key == "" {
				return fmt.Errorf("提供商 %s 存在空模型标识", provider.ID)
			}
			if _, exists := modelKeys[model.Key]; exists {
				return fmt.Errorf("提供商 %s 的模型标识重复: %s", provider.ID, model.Key)
			}
			modelKeys[model.Key] = struct{}{}
			if model.ContextLimit < 0 || model.InputLimit < 0 || model.OutputLimit < 0 {
				return fmt.Errorf("提供商 %s 的模型限制不能小于 0", provider.ID)
			}
		}
	}
	return nil
}

func isOpenCodeProtocol(protocol string) bool {
	_, known := openCodeSDKs[protocol]
	return known || protocol == "custom"
}

func resolveOpenCodeConfigPath() string {
	if configuredPath := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG")); configuredPath != "" {
		return absolutePath(configuredPath)
	}
	if configDir := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_DIR")); configDir != "" {
		return absolutePath(filepath.Join(configDir, "opencode.json"))
	}
	if configHome := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); configHome != "" {
		return absolutePath(filepath.Join(configHome, "opencode", "opencode.json"))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return absolutePath(filepath.Join(".config", "opencode", "opencode.json"))
	}
	return filepath.Join(home, ".config", "opencode", "opencode.json")
}

func absolutePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return abs
}

func readOpenCodeConfig(path string) (map[string]any, []byte, error) {
	return readClientJSONC(path, "OpenCode 根节点必须是对象", validateOpenCodeShape)
}

func mergeOpenCodeProviders(existing map[string]interface{}, providers []SaveOpenCodeProvider, fields openCodeFields) map[string]interface{} {
	result := make(map[string]interface{}, len(providers))
	mergeModel := mergeOpenCodeModel
	if fields.v2 {
		mergeModel = mergeOpenCodeV2Model
	}
	for _, provider := range providers {
		old := objectValue(existing[provider.ID])
		old[fields.sdk] = fields.packageForProtocol(provider.Protocol, provider.NPM)
		setOptionalString(old, "name", provider.Name)

		options := objectValue(old[fields.options])
		for key := range options {
			if key != "baseURL" && key != "apiKey" && (fields.v2 || key != "headers") {
				delete(options, key)
			}
		}
		for key, value := range provider.Options {
			options[key] = value
		}
		setOptionalString(options, "baseURL", provider.BaseURL)
		switch provider.APIKeyAction {
		case "replace":
			setOptionalString(options, "apiKey", provider.APIKey)
		case "remove":
			delete(options, "apiKey")
		}
		setOptionalObject(fields.headers(old, options), "headers", provider.Headers)
		setOptionalObject(old, fields.options, options)

		oldModels := objectValue(old["models"])
		models := make(map[string]interface{}, len(provider.Models))
		for _, model := range provider.Models {
			models[model.Key] = mergeModel(objectValue(oldModels[model.Key]), model)
		}
		setOptionalObject(old, "models", models)
		result[provider.ID] = old
	}
	return result
}

// mergeOpenCodeModel 只替换编辑器拥有的字段，保留模型及思考变体中的扩展字段。
func mergeOpenCodeModel(existing map[string]interface{}, model SaveOpenCodeModel) map[string]interface{} {
	oldVariants := objectValue(existing["variants"])
	variants := make(map[string]interface{}, len(model.Variants))

	applyOpenCodeImageDefaults(existing)
	setOptionalString(existing, "id", model.APIModelID)
	setOptionalString(existing, "name", model.Name)
	for name, variant := range model.Variants {
		value := copyObject(objectValue(oldVariants[name]))
		setOptionalString(value, "reasoningEffort", variant.ReasoningEffort)
		setOptionalObject(variants, name, value)
	}
	setOpenCodeModelLimits(existing, model)
	options := copyObject(model.Options)
	delete(options, "reasoningEffort")
	setOptionalString(options, "reasoningEffort", model.DefaultReasoningEffort)
	setOptionalObject(existing, "options", options)
	setOptionalObject(existing, "variants", variants)
	return existing
}

// mergeOpenCodeV2Model 写入 V2 原生模型字段，并把 V1 的 options/id/variants
// 结构就地迁移为本代字段，避免同一模型混用两代嵌套格式。
func mergeOpenCodeV2Model(existing map[string]interface{}, model SaveOpenCodeModel) map[string]interface{} {
	settings := objectValue(existing["settings"])
	if len(settings) == 0 {
		settings = copyObject(objectValue(existing["options"]))
	}
	inputs, outputs := openCodeCapabilityValues(model.Options)
	for _, key := range []string{"attachment", "modalities", "reasoningEffort"} {
		delete(settings, key)
	}
	for key, value := range model.Options {
		if key != "attachment" && key != "modalities" && key != "reasoningEffort" {
			settings[key] = value
		}
	}
	// V2 用模型级 settings.reasoningEffort 表示默认思考等级，变体仍按需覆盖。
	setOptionalString(settings, "reasoningEffort", model.DefaultReasoningEffort)

	apiModelID := strings.TrimSpace(model.APIModelID)
	if apiModelID == "" {
		apiModelID = codec.StringValue(existing["modelID"])
	}
	setOptionalString(existing, "modelID", apiModelID)
	setOptionalString(existing, "name", model.Name)
	delete(existing, "id")
	delete(existing, "options")

	capabilities := copyObject(objectValue(existing["capabilities"]))
	capabilities["input"] = stringListInterface(inputs)
	if len(outputs) > 0 {
		capabilities["output"] = stringListInterface(outputs)
	} else if _, configured := capabilities["output"]; !configured {
		capabilities["output"] = stringListInterface([]string{"text"})
	}
	existing["capabilities"] = capabilities

	variants := mergeOpenCodeV2Variants(existing["variants"], model.Variants)
	if len(variants) > 0 {
		existing["variants"] = variants
	} else {
		delete(existing, "variants")
	}
	setOptionalObject(existing, "settings", settings)
	setOpenCodeModelLimits(existing, model)
	return existing
}

func setOpenCodeModelLimits(existing map[string]interface{}, model SaveOpenCodeModel) {
	limits := copyObject(objectValue(existing["limit"]))
	for key, value := range map[string]int{
		"context": model.ContextLimit,
		"input":   model.InputLimit,
		"output":  model.OutputLimit,
	} {
		delete(limits, key)
		if value > 0 {
			limits[key] = value
		}
	}
	setOptionalObject(existing, "limit", limits)
}

// openCodeCapabilityValues 读取编辑器提交的识图开关（仍沿用 V1 字段名），
// 转换为 V2 capabilities.input/output；输入未配置时默认启用图片输入。
func openCodeCapabilityValues(options map[string]interface{}) ([]string, []string) {
	modalities := objectValue(options["modalities"])
	inputs := stringListValue(modalities["input"])
	outputs := stringListValue(modalities["output"])
	if len(inputs) == 0 {
		if attachment, exists := options["attachment"]; exists && attachment == false {
			inputs = []string{"text"}
		} else {
			inputs = []string{"text", "image"}
		}
	}
	return inputs, outputs
}

func mergeOpenCodeV2Variants(raw interface{}, variants map[string]SaveOpenCodeVariant) []interface{} {
	existing := map[string]map[string]interface{}{}
	switch value := raw.(type) {
	case []interface{}:
		for _, item := range value {
			entry := objectValue(item)
			id := codec.StringValue(entry["id"])
			if id != "" {
				existing[id] = entry
			}
		}
	case map[string]interface{}:
		for id, item := range value {
			existing[id] = objectValue(item)
		}
	}
	names := make([]string, 0, len(variants))
	for name := range variants {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]interface{}, 0, len(names))
	for _, name := range names {
		entry := copyObject(existing[name])
		entry["id"] = name
		settings := objectValue(entry["settings"])
		setOptionalString(settings, "reasoningEffort", variants[name].ReasoningEffort)
		setOptionalObject(entry, "settings", settings)
		delete(entry, "reasoningEffort")
		result = append(result, entry)
	}
	return result
}

func stringListInterface(values []string) []interface{} {
	result := make([]interface{}, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

// applyOpenCodeImageDefaults declares image attachment support without replacing configured capabilities.
func applyOpenCodeImageDefaults(model map[string]interface{}) {
	if _, configured := model["attachment"]; !configured {
		model["attachment"] = true
	}
	if _, configured := model["modalities"]; !configured {
		model["modalities"] = map[string]interface{}{
			"input":  []string{"text", "image"},
			"output": []string{"text"},
		}
	}
}

var openCodeSDKs = map[string]string{
	"chat":      "@ai-sdk/openai-compatible",
	"messages":  "@ai-sdk/anthropic",
	"responses": "@ai-sdk/openai",
	"gemini":    "@ai-sdk/google",
}

func (f openCodeFields) packageForProtocol(protocol, configured string) string {
	configured = strings.TrimSpace(configured)
	if f.v2 && strings.HasPrefix(configured, "@opencode/") {
		return configured
	}
	if protocol == "custom" {
		if f.v2 {
			return normalizeOpenCodePackage(configured)
		}
		return strings.TrimPrefix(configured, "aisdk:")
	}
	sdk := openCodeSDKs[protocol]
	if sdk == "" {
		sdk = openCodeSDKs["chat"]
	}
	if f.v2 {
		return "aisdk:" + sdk
	}
	return sdk
}

func normalizeOpenCodePackage(pkg string) string {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" || strings.Contains(pkg, ":") || strings.HasPrefix(pkg, "@opencode/") {
		return pkg
	}
	return "aisdk:" + pkg
}

func (f openCodeFields) protocolForPackage(name string) string {
	if f.v2 {
		name = strings.TrimPrefix(strings.TrimSpace(name), "aisdk:")
		name = strings.TrimPrefix(name, "@opencode/ai/providers/")
		if name == "gemini" {
			return "gemini"
		}
	}
	if name == "" {
		return "chat"
	}
	for protocol, pkg := range openCodeSDKs {
		if name == pkg || (f.v2 && name == strings.TrimPrefix(pkg, "@ai-sdk/")) {
			return protocol
		}
	}
	return "custom"
}

func openCodeProviderViews(root map[string]interface{}, format string) []OpenCodeProviderView {
	fields := openCodeProviderFields(format)
	providers := objectValue(root[fields.providers])
	result := make([]OpenCodeProviderView, 0, len(providers))
	for id, rawProvider := range providers {
		provider := objectValue(rawProvider)
		options := objectValue(provider[fields.options])
		apiKey := codec.StringValue(options["apiKey"])
		sdk := codec.StringValue(provider[fields.sdk])
		viewOptions := copyObject(options)
		delete(viewOptions, "apiKey")
		delete(viewOptions, "baseURL")
		if !fields.v2 {
			delete(viewOptions, "headers")
		}
		result = append(result, OpenCodeProviderView{
			ID: id, Name: codec.StringValue(provider["name"]), Protocol: fields.protocolForPackage(sdk), NPM: sdk,
			Headers: stringMapValue(fields.headers(provider, options)["headers"]),
			BaseURL: codec.StringValue(options["baseURL"]), APIKeyMasked: maskOpenCodeSecret(apiKey),
			APIKeyPresent: apiKey != "", Options: viewOptions,
			Models: openCodeModelViews(objectValue(provider["models"]), format),
		})
	}
	return result
}

func openCodeModelViews(models map[string]interface{}, format string) []OpenCodeModelView {
	result := make([]OpenCodeModelView, 0, len(models))
	for key, rawModel := range models {
		model := objectValue(rawModel)
		limits := objectValue(model["limit"])
		view := OpenCodeModelView{
			Key:                    key,
			APIModelID:             codec.StringValue(model["id"]),
			Name:                   codec.StringValue(model["name"]),
			ContextLimit:           intValue(limits["context"]),
			InputLimit:             intValue(limits["input"]),
			OutputLimit:            intValue(limits["output"]),
			DefaultReasoningEffort: codec.StringValue(objectValue(model["options"])["reasoningEffort"]),
			Options:                copyObject(objectValue(model["options"])),
			Variants:               openCodeVariantViews(objectValue(model["variants"])),
		}
		// 默认思考等级由独立控件维护，不再混在高级 options 中。
		delete(view.Options, "reasoningEffort")
		if format == openCodeFormatV2 {
			view.APIModelID = codec.StringValue(model["modelID"])
			if view.APIModelID == "" {
				// 兼容尚未转换完成的 V1 字段。
				view.APIModelID = codec.StringValue(model["id"])
			}
			settings := objectValue(model["settings"])
			if len(settings) == 0 {
				settings = objectValue(model["options"])
			}
			view.DefaultReasoningEffort = codec.StringValue(settings["reasoningEffort"])
			if view.DefaultReasoningEffort == "" {
				// 兼容同一模型条目中残留的 V1 options 字段。
				view.DefaultReasoningEffort = codec.StringValue(objectValue(model["options"])["reasoningEffort"])
			}
			view.Options = openCodeV2ModelOptions(model)
			view.Variants = openCodeV2VariantViews(model["variants"])
		}
		result = append(result, view)
	}
	return result
}

func openCodeVariantViews(variants map[string]interface{}) map[string]OpenCodeVariantView {
	result := make(map[string]OpenCodeVariantView, len(variants))
	for name, rawVariant := range variants {
		variant := objectValue(rawVariant)
		result[name] = OpenCodeVariantView{
			ReasoningEffort: codec.StringValue(variant["reasoningEffort"]),
		}
	}
	return result
}

// openCodeV2VariantViews 把 V2 的变体数组合并回前端使用的名称映射；
// 同时容忍尚未转换完成的 V1 名称对象。
func openCodeV2VariantViews(raw interface{}) map[string]OpenCodeVariantView {
	result := map[string]OpenCodeVariantView{}
	switch variants := raw.(type) {
	case []interface{}:
		for _, rawVariant := range variants {
			variant := objectValue(rawVariant)
			name := codec.StringValue(variant["id"])
			if name == "" {
				continue
			}
			settings := objectValue(variant["settings"])
			result[name] = OpenCodeVariantView{ReasoningEffort: codec.StringValue(settings["reasoningEffort"])}
		}
	case map[string]interface{}:
		return openCodeVariantViews(variants)
	}
	return result
}

// openCodeV2ModelOptions 把 V2 capabilities 映射为前端使用的 V1 识图开关字段，
// 让同一个编辑器同时适配两代配置。前端只读取这些字段，不把它们当作高级选项保存。
func openCodeV2ModelOptions(model map[string]interface{}) map[string]interface{} {
	settings := objectValue(model["settings"])
	if len(settings) == 0 {
		// 兼容仍在 providers 下使用 V1 options 的模型条目。
		settings = objectValue(model["options"])
	}
	options := copyObject(settings)
	delete(options, "reasoningEffort")
	capabilities := objectValue(model["capabilities"])
	inputs := stringListValue(capabilities["input"])
	outputs := stringListValue(capabilities["output"])
	if len(inputs) == 0 && len(outputs) == 0 {
		return options
	}
	options["modalities"] = map[string]interface{}{"input": inputs, "output": outputs}
	options["attachment"] = slices.Contains(inputs, "image")
	return options
}

func stringListValue(value interface{}) []string {
	items, ok := value.([]interface{})
	if !ok {
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			result = append(result, text)
		}
	}
	return result
}

func maskOpenCodeSecret(secret string) string {
	if secret == "" {
		return ""
	}
	if strings.HasPrefix(secret, "{env:") && strings.HasSuffix(secret, "}") {
		return secret
	}
	if len(secret) <= 8 {
		return "已配置"
	}
	return secret[:4] + "..." + secret[len(secret)-4:]
}
