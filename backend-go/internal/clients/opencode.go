package clients

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/filetxn"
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
	Providers []SaveOpenCodeProvider `json:"providers"`
	Revision  *string                `json:"revision"`
}

type SaveOpenCodeProvider struct {
	ID           string                 `json:"id"`
	Name         string                 `json:"name"`
	Protocol     string                 `json:"protocol"`
	NPM          string                 `json:"npm"`
	BaseURL      string                 `json:"baseUrl"`
	APIKeyAction string                 `json:"apiKeyAction"`
	APIKey       string                 `json:"apiKey"`
	Headers      map[string]string      `json:"headers"`
	Options      map[string]interface{} `json:"options"`
	Models       []SaveOpenCodeModel    `json:"models"`
}

type SaveOpenCodeModel struct {
	Key                    string                         `json:"key"`
	APIModelID             string                         `json:"apiModelId"`
	Name                   string                         `json:"name"`
	ContextLimit           int                            `json:"contextLimit"`
	InputLimit             int                            `json:"inputLimit"`
	OutputLimit            int                            `json:"outputLimit"`
	DefaultReasoningEffort string                         `json:"defaultReasoningEffort"`
	ThinkingSignature      string                         `json:"thinkingSignature,omitempty"`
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

	path, err := agentpaths.OpenCodeConfig()
	if err != nil {
		return OpenCodeConfigResponse{}, err
	}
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
	if req.Providers == nil {
		return errors.New("OpenCode 配置请求无效")
	}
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
			switch model.ThinkingSignature {
			case "":
			case "inherit", "allow", "require":
				if provider.Protocol != "messages" {
					return fmt.Errorf("模型 %s 的历史思考签名仅适用于 Messages", model.Key)
				}
			default:
				return fmt.Errorf("模型 %s 的历史思考签名设置无效", model.Key)
			}
			if model.ContextLimit < 0 || model.InputLimit < 0 || model.OutputLimit < 0 {
				return fmt.Errorf("提供商 %s 的模型限制不能小于 0", provider.ID)
			}
		}
	}
	return nil
}

var openCodeSDKs = map[string]string{
	"chat":      "@ai-sdk/openai-compatible",
	"messages":  "@ai-sdk/anthropic",
	"responses": "@ai-sdk/openai",
	"gemini":    "@ai-sdk/google",
}

func isOpenCodeProtocol(protocol string) bool {
	_, known := openCodeSDKs[protocol]
	return known || protocol == "custom"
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
		name = strings.TrimSpace(name)
		if name == "@opencode/ai/providers/anthropic-compatible" || name == "@opencode/ai/providers/zai-coding-plan/messages" {
			return "messages"
		}
		name = strings.TrimPrefix(name, "aisdk:")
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

func saveOpenCodeConfiguration(req SaveOpenCodeConfigRequest) (string, string, error) {
	if req.Revision == nil {
		return "", "", filetxn.ErrRevisionRequired
	}
	openCodeConfigMu.Lock()
	defer openCodeConfigMu.Unlock()

	path, err := agentpaths.OpenCodeConfig()
	if err != nil {
		return "", "", err
	}
	root, raw, err := readOpenCodeConfig(path)
	if err != nil {
		return path, "", fmt.Errorf("读取 OpenCode 配置失败: %w", err)
	}
	if *req.Revision != sha256HexOrEmpty(raw) {
		return path, "", filetxn.ErrConflict
	}
	if _, exists := root["$schema"]; !exists {
		root["$schema"] = openCodeSchemaURL
	}
	// 写入格式跟随已安装的 OpenCode 主版本；跨代保存时迁移并移除旧字段。
	fileFormat := openCodeConfigFormat(root)
	source := openCodeProviderFields(fileFormat)
	fields := openCodeProviderFields(openCodeTargetFormat(fileFormat))
	if !fields.v2 {
		for _, provider := range req.Providers {
			for _, model := range provider.Models {
				if model.ThinkingSignature != "" {
					return path, "", invalidClientInput(fmt.Errorf("历史思考签名需要 OpenCode V2，请刷新配置"))
				}
			}
		}
	}
	root[fields.providers] = mergeOpenCodeProviders(objectValue(root[source.providers]), req.Providers, source, fields)
	for _, field := range []string{"provider", "providers"} {
		if field != fields.providers {
			delete(root, field)
		}
	}
	data, err := writeClientJSON(path, "OpenCode", raw, root)
	if err != nil {
		return path, "", err
	}
	return path, sha256HexOrEmpty(data), nil
}
