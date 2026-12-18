// Package settings 提供系统设置和客户端伪装管理接口。
package settings

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/extensions"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

func withSkillsLock(skillsAPI *clients.SkillsAPI, fn func() error) error {
	if skillsAPI != nil {
		return skillsAPI.WithLock(fn)
	}
	return fn()
}

// ExportConfig 仅通过管理鉴权入口提供完整配置，含还原所需的渠道凭据。
// 默认导出 ZIP 归档（含 config.json 与 settings/*.json）；传 format=json 时返回单文件 JSON 快照。
func ExportConfig(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		common.NoStore(c)
		if strings.EqualFold(strings.TrimSpace(c.Query("format")), "json") {
			data, err := cfgManager.ExportConfig()
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("导出配置失败: %v", err)})
				return
			}
			c.Header("Content-Disposition", `attachment; filename="config.json"`)
			c.Data(http.StatusOK, "application/json; charset=utf-8", data)
			return
		}
		data, err := cfgManager.ExportConfigZip()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("导出配置失败: %v", err)})
			return
		}
		c.Header("Content-Disposition", `attachment; filename="api-proxy-config.zip"`)
		c.Data(http.StatusOK, "application/zip", data)
	}
}

// ImportConfig 在线校验并替换运行中的配置，支持 .zip 归档与旧版单文件 config.json，无需重启。
func ImportConfig(cfgManager *config.ConfigManager, skillsAPI *clients.SkillsAPI, wakeSchedules func()) gin.HandlerFunc {
	return func(c *gin.Context) {
		common.NoStore(c)
		raw, err := readConfigImportPayload(c)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		var result config.ConfigImportResult
		err = withSkillsLock(skillsAPI, func() error {
			var importErr error
			result, importErr = cfgManager.ImportConfigArchive(raw)
			return importErr
		})
		if err != nil && !config.IsCommittedError(err) {
			common.WriteSaveError(c, "导入配置失败", err)
			return
		}
		if wakeSchedules != nil {
			wakeSchedules()
		}
		if err != nil {
			common.WriteSaveError(c, "导入配置失败", err)
			return
		}
		effective := cfgManager.GetSettings()
		revision, revErr := config.ContentSafetyFingerprint(effective.ContentSafety)
		if revErr != nil {
			common.WriteSaveError(c, "获取生效设置失败", &atomicfile.CommittedError{Phase: "content_safety_revision", Err: revErr})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"importedFiles":         result.ImportedFiles,
			"settings":              effective,
			"configReload":          cfgManager.GetReloadStatus(),
			"contentSafetyRevision": revision,
		})
	}
}

func readConfigImportPayload(c *gin.Context) ([]byte, error) {
	maxBytes := int64(config.MaxConfigImportBytes)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+1<<20)
	if strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "multipart/form-data") {
		header, err := c.FormFile("file")
		if err != nil {
			return nil, fmt.Errorf("请选择要导入的配置压缩包或 JSON 文件")
		}
		if header.Size > maxBytes {
			return nil, fmt.Errorf("上传的配置文件超过 %d MiB 上限", config.MaxConfigImportBytes>>20)
		}
		f, err := header.Open()
		if err != nil {
			return nil, fmt.Errorf("读取上传文件失败: %w", err)
		}
		data, readErr := utils.ReadAllWithLimit(f, header.Size, maxBytes)
		closeErr := f.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return nil, fmt.Errorf("读取上传文件失败: %w", err)
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("上传的配置文件超过 %d MiB 上限", config.MaxConfigImportBytes>>20)
		}
		return data, nil
	}
	data, err := utils.ReadAllWithLimit(c.Request.Body, c.Request.ContentLength, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("读取配置内容失败: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("上传的配置文件超过 %d MiB 上限", config.MaxConfigImportBytes>>20)
	}
	return data, nil
}

// GetSettings 获取可由管理界面维护的全局设置。
func GetSettings(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		common.NoStore(c)
		effective := cfgManager.GetSettings()
		revision, err := config.ContentSafetyFingerprint(effective.ContentSafety)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, struct {
			config.SettingsConfig
			ConfigReload          config.ConfigReloadStatus `json:"configReload"`
			ContentSafetyRevision string                    `json:"contentSafetyRevision"`
		}{effective, cfgManager.GetReloadStatus(), revision})
	}
}

// UpdateSettings 更新管理界面开放的全局设置。未提交的设置分类保持原值。
func UpdateSettings(cfgManager *config.ConfigManager, skillsAPI *clients.SkillsAPI) gin.HandlerFunc {
	return func(c *gin.Context) {
		common.NoStore(c)
		var patch config.SettingsPatch
		if !common.BindJSON(c, &patch, "无效的设置参数") {
			return
		}

		save := func() error { return cfgManager.PatchSettings(patch) }
		var err error
		if patch.Extensions == nil {
			err = save()
		} else {
			err = withSkillsLock(skillsAPI, func() error {
				previous := cfgManager.GetSettings().Extensions
				next := config.NormalizeExtensionsSettings(*patch.Extensions)
				if err := config.ValidateExtensionsSettings(next); err != nil {
					return err
				}
				oldDir, err := config.ResolveSkillsDir(previous.SkillsDir)
				if err != nil {
					return err
				}
				newDir, err := config.ResolveSkillsDir(next.SkillsDir)
				if err != nil {
					return err
				}
				patch.ExpectedExtensions = &previous
				if config.SamePath(oldDir, newDir) {
					return save()
				}

				migrated, rollback, err := extensions.MigrateSkillsDir(oldDir, newDir)
				if err != nil {
					return err
				}
				saveErr := save()
				if saveErr != nil && !config.IsCommittedError(saveErr) {
					if migrated && rollback != nil {
						if rollbackErr := rollback(); rollbackErr != nil {
							return errors.Join(saveErr, fmt.Errorf("恢复 Skills 目录失败: %w", rollbackErr))
						}
					}
					return saveErr
				}
				// 配置已提交时必须完成迁移收尾，即使目录同步发出了告警。
				if migrated {
					if err := extensions.FinalizeSkillsMigration(oldDir, newDir); err != nil {
						return errors.Join(saveErr, &atomicfile.CommittedError{Phase: atomicfile.PhaseDirSync, Err: err})
					}
				}
				return saveErr
			})
		}
		if err != nil {
			common.WriteSaveError(c, "保存全局设置失败", err)
			return
		}
		effective := cfgManager.GetSettings()
		revision, err := config.ContentSafetyFingerprint(effective.ContentSafety)
		if err != nil {
			common.WriteSaveError(c, "获取生效设置失败", &atomicfile.CommittedError{Phase: "content_safety_revision", Err: err})
			return
		}
		c.JSON(http.StatusOK, struct {
			config.SettingsConfig
			ContentSafetyRevision string `json:"contentSafetyRevision"`
		}{effective, revision})
	}
}

func GetFuzzyMode(cfg *config.ConfigManager) gin.HandlerFunc {
	return getProtocolToggle("fuzzyMode", cfg.FuzzyModeSnapshot)
}

func GetCircuitBreaker(cfg *config.ConfigManager) gin.HandlerFunc {
	return getProtocolToggle("circuitBreaker", cfg.CircuitBreakerSnapshot)
}

func getProtocolToggle(name string, snapshot func() (bool, map[string]bool)) gin.HandlerFunc {
	return func(c *gin.Context) {
		enabled, overrides := snapshot()
		c.JSON(http.StatusOK, gin.H{name + "Enabled": enabled, name + "ByProtocol": overrides})
	}
}

func SetFuzzyMode(cfg *config.ConfigManager) gin.HandlerFunc {
	return setProtocolToggle("fuzzyMode", "保存自动故障转移设置失败", cfg.SetFuzzyModeEnabled, cfg.SetFuzzyModeForProtocol)
}

func SetCircuitBreaker(cfg *config.ConfigManager) gin.HandlerFunc {
	return setProtocolToggle("circuitBreaker", "保存熔断机制设置失败", cfg.SetCircuitBreakerEnabled, cfg.SetCircuitBreakerForProtocol)
}

func setProtocolToggle(name, message string, setGlobal func(bool) error, setProtocol func(string, bool) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Enabled  *bool   `json:"enabled"`
			Protocol *string `json:"protocol"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "必须提供 enabled 布尔值"})
			return
		}
		var err error
		switch {
		case req.Protocol == nil:
			err = setGlobal(*req.Enabled)
		case slices.Contains(config.ChannelKinds(), *req.Protocol):
			err = setProtocol(*req.Protocol, *req.Enabled)
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的渠道协议"})
			return
		}
		if err != nil {
			common.WriteSaveError(c, message, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, name + "Enabled": *req.Enabled})
	}
}

// GetClientDisguise 获取 Messages 与 Responses 的客户端伪装状态及生效版本。
func GetClientDisguise(cfgManager *config.ConfigManager, syncer *clients.DisguiseSyncer) gin.HandlerFunc {
	return func(c *gin.Context) {
		if syncer == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "版本同步任务未初始化"})
			return
		}
		versions := upstreamreq.GetDisguiseVersionsSnapshot()
		status := syncer.Status()
		identities := cfgManager.ClientDisguiseByProtocolSnapshot()
		c.JSON(http.StatusOK, gin.H{
			"identitiesByProtocol":        identities,
			"effectiveClaudeVersion":      versions.EffectiveClaude,
			"effectiveCodexVersion":       versions.EffectiveCodex,
			"effectiveAntigravityVersion": versions.EffectiveAntigravity,
			"effectiveOpenCodeVersion":    versions.EffectiveOpenCode,
			"latestClaudeVersion":         versions.LatestClaude,
			"latestCodexVersion":          versions.LatestCodex,
			"latestAntigravityVersion":    versions.LatestAntigravity,
			"latestOpenCodeVersion":       versions.LatestOpenCode,
			"antigravityPrompt":           upstreamreq.AntigravityIdentityStatus(),
			"customIdentityPatterns":      cfgManager.GetSettings().Disguise.IdentityPatterns,
			"builtinIdentityPatterns":     upstreamreq.BuiltinIdentityPatterns(),
			"sync":                        status,
		})
	}
}

// RefreshClientDisguise 排队查询并立即返回，不将保存设置挂在外部网络上。
func RefreshClientDisguise(syncer *clients.DisguiseSyncer) gin.HandlerFunc {
	return func(c *gin.Context) {
		if syncer == nil || !syncer.RequestSync() {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "版本同步任务未运行或正在停止"})
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"queued": true})
	}
}

// SetClientDisguise 设置指定协议的客户端伪装身份。
// 兼容旧调用：只传 enabled 时，开启按协议选择默认身份（messages → Claude Code，其余 → Codex）。
func SetClientDisguise(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Protocol string `json:"protocol" binding:"required"`
			Identity string `json:"identity"`
			Enabled  *bool  `json:"enabled"`
		}

		if !common.BindJSON(c, &req, "无效的请求参数") {
			return
		}

		if !config.IsClientDisguiseProtocol(req.Protocol) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "protocol 仅支持 messages、responses、chat 或 gemini"})
			return
		}

		identity := strings.TrimSpace(req.Identity)
		if identity == "" && req.Enabled != nil {
			if !*req.Enabled {
				identity = config.ClientDisguiseOff
			} else if req.Protocol == "messages" {
				identity = config.ClientDisguiseClaudeCode
			} else {
				identity = config.ClientDisguiseCodex
			}
		}
		if !config.IsClientDisguiseIdentity(identity) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "identity 仅支持 off、claude-code、codex、antigravity 或 opencode"})
			return
		}
		if req.Protocol == "gemini" && identity != config.ClientDisguiseAntigravity {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Gemini 入口固定伪装为 Antigravity CLI，无需设置"})
			return
		}

		if err := cfgManager.SetClientDisguiseIdentity(req.Protocol, identity); err != nil {
			common.WriteSaveError(c, "保存客户端伪装设置失败", err)
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"protocol": req.Protocol,
			"identity": identity,
			"enabled":  identity != config.ClientDisguiseOff,
		})
	}
}
