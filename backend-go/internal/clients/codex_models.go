package clients

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"insistanan/api-proxy/internal/clients/filetxn"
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
	configRaw, err := filetxn.Read(configPath)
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
	switch req.Action {
	case "upsert", "resetBuiltin", "syncBuiltin":
		builtin, err := loadCodexBuiltinCatalog(ctx, true)
		if err != nil {
			return response, fmt.Errorf("获取 Codex 内置模型清单失败: %w", err)
		}
		var updated codexCatalogWriteResult
		changed, operation := true, "更新"
		switch req.Action {
		case "upsert":
			operation = "保存"
			updated, err = upsertCodexModelCatalog(modelsPath, codexModelUpsertInput{
				Slug:                  strings.TrimSpace(req.Slug),
				DisplayName:           strings.TrimSpace(req.DisplayName),
				Description:           strings.TrimSpace(req.Description),
				SupportsImage:         req.SupportsImage,
				SupportsFast:          req.SupportsFast,
				SupportsPersistent:    req.SupportsPersistent,
				ContextWindow:         req.ContextWindow,
				DefaultReasoningLevel: strings.TrimSpace(req.DefaultReasoningLevel),
			}, builtin)
		case "resetBuiltin":
			updated, err = resetCodexBuiltinModel(modelsPath, strings.TrimSpace(req.Slug), builtin)
		case "syncBuiltin":
			updated, changed, err = syncCodexModelCatalog(modelsPath, builtin)
		}
		if err != nil {
			return response, err
		}
		if !changed {
			break
		}
		if filetxn.Revision(updated.previous) != filetxn.Revision(modelsRaw) {
			return response, clientFileError(filetxn.ErrConflict)
		}
		if err := writeCodexFile(modelsPath, updated.previous, updated.data); err != nil {
			return response, clientFileError(fmt.Errorf("%s models.json 失败: %w", operation, err))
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

func validateCodexModelCatalogRequest(req SaveCodexModelCatalogRequest) error {
	switch req.Action {
	case "upsert", "delete", "setDefault", "syncBuiltin", "resetBuiltin":
	default:
		return newCodexInputError("action 仅支持 upsert / delete / setDefault / syncBuiltin / resetBuiltin")
	}
	if req.Action == "syncBuiltin" {
		return nil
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
