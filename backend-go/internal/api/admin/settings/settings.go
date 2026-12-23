// Package settings 提供系统设置和客户端伪装管理接口。
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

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
func ExportConfig(cfgManager *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		if strings.EqualFold(strings.TrimSpace(c.Query("format")), "json") {
			data, err := cfgManager.ExportConfig()
			if err != nil {
				c.JSON(http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("导出配置失败: %v", err)})
				return
			}
			c.Header("Content-Disposition", `attachment; filename="config.json"`)
			c.Data(http.StatusOK, "application/json; charset=utf-8", data)
			return
		}
		data, err := cfgManager.ExportConfigZip()
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("导出配置失败: %v", err)})
			return
		}
		c.Header("Content-Disposition", `attachment; filename="api-proxy-config.zip"`)
		c.Data(http.StatusOK, "application/zip", data)
	})
}

// ImportConfig 在线校验并替换运行中的配置，支持 .zip 归档与旧版单文件 config.json，无需重启。
func ImportConfig(cfgManager *config.ConfigManager, skillsAPI *clients.SkillsAPI, wakeSchedules func()) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		raw, err := readConfigImportPayload(c)
		if err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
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
		c.JSON(http.StatusOK, map[string]any{
			"importedFiles":         result.ImportedFiles,
			"settings":              effective,
			"configReload":          cfgManager.GetReloadStatus(),
			"contentSafetyRevision": revision,
		})
	})
}

func readConfigImportPayload(c *common.Context) ([]byte, error) {
	maxBytes := int64(config.MaxConfigImportBytes)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+1<<20)
	if strings.HasPrefix(strings.ToLower(c.Request.Header.Get("Content-Type")), "multipart/form-data") {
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
func GetSettings(cfgManager *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		effective := cfgManager.GetSettings()
		revision, err := config.ContentSafetyFingerprint(effective.ContentSafety)
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, struct {
			config.SettingsConfig
			ConfigReload          config.ConfigReloadStatus `json:"configReload"`
			ContentSafetyRevision string                    `json:"contentSafetyRevision"`
		}{effective, cfgManager.GetReloadStatus(), revision})
	})
}

// UpdateSettings 更新管理界面开放的全局设置。未提交的设置分类保持原值。
func UpdateSettings(cfgManager *config.ConfigManager, skillsAPI *clients.SkillsAPI) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		var patch config.SettingsPatch
		if !common.BindJSONOrError(c, &patch, "无效的设置参数") {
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
	})
}

func GetFuzzyMode(cfg *config.ConfigManager) http.HandlerFunc {
	return getProtocolToggle("fuzzyMode", cfg.FuzzyModeSnapshot)
}

func GetCircuitBreaker(cfg *config.ConfigManager) http.HandlerFunc {
	return getProtocolToggle("circuitBreaker", cfg.CircuitBreakerSnapshot)
}

func getProtocolToggle(name string, snapshot func() (bool, map[string]bool)) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		enabled, overrides := snapshot()
		c.JSON(http.StatusOK, map[string]any{name + "Enabled": enabled, name + "ByProtocol": overrides})
	})
}

func SetFuzzyMode(cfg *config.ConfigManager) http.HandlerFunc {
	return setProtocolToggle("fuzzyMode", "保存自动故障转移设置失败", cfg.SetFuzzyModeEnabled, cfg.SetFuzzyModeForProtocol)
}

func SetCircuitBreaker(cfg *config.ConfigManager) http.HandlerFunc {
	return setProtocolToggle("circuitBreaker", "保存熔断机制设置失败", cfg.SetCircuitBreakerEnabled, cfg.SetCircuitBreakerForProtocol)
}

// 协议名拼错不能降级成全局操作；只接受一个、且字段完整匹配的 JSON 对象。
func readProtocolSetting(c *common.Context, target any) bool {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, map[string]string{"error": "协议设置格式无效，请检查字段名称和取值"})
		return false
	}
	return true
}

func setProtocolToggle(name, message string, setGlobal func(bool) error, setProtocol func(string, bool) error) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		// 只有省略 protocol 才表示全局设置，显式 null 必须拒绝。
		var protocol *string
		req := struct {
			Enabled  *bool    `json:"enabled"`
			Protocol **string `json:"protocol"`
		}{Protocol: &protocol}
		if !readProtocolSetting(c, &req) {
			return
		}
		if req.Enabled == nil || req.Protocol == nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "必须提供 enabled 布尔值，protocol 不能为 null"})
			return
		}
		var err error
		if protocol == nil {
			err = setGlobal(*req.Enabled)
		} else {
			err = setProtocol(*protocol, *req.Enabled)
		}
		if err != nil {
			common.WriteSaveError(c, message, err)
			return
		}
		result := map[string]any{"success": true, name + "Enabled": *req.Enabled}
		if protocol != nil {
			result["protocol"] = *protocol
		}
		c.JSON(http.StatusOK, result)
	})
}

// GetClientDisguise 获取各对话入口的客户端伪装状态及生效版本。
func GetClientDisguise(cfgManager *config.ConfigManager, syncer *clients.DisguiseSyncer) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if syncer == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "版本同步任务未初始化"})
			return
		}
		common.NoStore(c)
		versions := upstreamreq.GetDisguiseVersionsSnapshot()
		status := syncer.Status()
		identities := cfgManager.ClientDisguiseByProtocolSnapshot()
		c.JSON(http.StatusOK, map[string]any{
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
			"customIdentityPatterns":      cfgManager.GetDisguiseSettings().IdentityPatterns,
			"builtinIdentityPatterns":     upstreamreq.BuiltinIdentityPatterns(),
			"sync":                        status,
		})
	})
}

// RefreshClientDisguise 排队查询并立即返回，不将保存设置挂在外部网络上。
func RefreshClientDisguise(syncer *clients.DisguiseSyncer) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if syncer == nil || !syncer.RequestSync() {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "版本同步任务未运行或正在停止"})
			return
		}
		c.JSON(http.StatusAccepted, map[string]any{"queued": true})
	})
}

// SetClientDisguise 设置指定协议的客户端伪装身份。
func SetClientDisguise(cfgManager *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var req struct {
			Protocol string `json:"protocol"`
			Identity string `json:"identity"`
		}
		if !readProtocolSetting(c, &req) {
			return
		}
		req.Identity = strings.TrimSpace(req.Identity)
		if err := cfgManager.SetClientDisguiseIdentity(req.Protocol, req.Identity); err != nil {
			common.WriteSaveError(c, "保存客户端伪装设置失败", err)
			return
		}
		c.JSON(http.StatusOK, req)
	})
}
