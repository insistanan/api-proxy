// Package settings 提供系统设置和客户端伪装管理接口。
package settings

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	adminshared "insistanan/api-proxy/internal/api/admin/shared"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/extensions"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

// ExportConfig 仅通过管理鉴权入口提供完整配置，含还原所需的渠道凭据。
func ExportConfig(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		data, err := cfgManager.ExportConfig()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("导出配置失败: %v", err)})
			return
		}
		c.Header("Content-Disposition", `attachment; filename="config.json"`)
		c.Data(http.StatusOK, "application/json; charset=utf-8", data)
	}
}

// GetSettings 获取可由管理界面维护的全局设置。
func GetSettings(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, struct {
			config.SettingsConfig
			ConfigReload config.ConfigReloadStatus `json:"configReload"`
		}{cfgManager.GetSettings(), cfgManager.GetReloadStatus()})
	}
}

// UpdateSettings 更新管理界面开放的全局设置。未提交的设置分类保持原值。
func UpdateSettings(cfgManager *config.ConfigManager, skillsAPI *clients.SkillsAPI) gin.HandlerFunc {
	return func(c *gin.Context) {
		var patch config.SettingsPatch
		if err := c.ShouldBindJSON(&patch); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的设置参数"})
			return
		}

		save := func() error { return cfgManager.PatchSettings(patch) }
		var err error
		if patch.Extensions == nil {
			err = save()
		} else {
			err = adminshared.WithSkillsLock(skillsAPI, func() error {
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
		c.JSON(http.StatusOK, cfgManager.GetSettings())
	}
}

// GetFuzzyMode 获取 Fuzzy 模式状态
func GetFuzzyMode(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		enabled, modes := cfgManager.FuzzyModeSnapshot()
		c.JSON(200, gin.H{
			"fuzzyModeEnabled":    enabled,
			"fuzzyModeByProtocol": modes,
		})
	}
}

// SetFuzzyMode 设置 Fuzzy 模式状态
func SetFuzzyMode(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Enabled  *bool   `json:"enabled"`
			Protocol *string `json:"protocol"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
			c.JSON(400, gin.H{"error": "必须提供 enabled 布尔值"})
			return
		}

		var err error
		switch {
		case req.Protocol == nil:
			err = cfgManager.SetFuzzyModeEnabled(*req.Enabled)
		case slices.Contains(config.ChannelKinds(), *req.Protocol):
			err = cfgManager.SetFuzzyModeForProtocol(*req.Protocol, *req.Enabled)
		default:
			c.JSON(400, gin.H{"error": "不支持的渠道协议"})
			return
		}
		if err != nil {
			common.WriteSaveError(c, "保存自动故障转移设置失败", err)
			return
		}

		c.JSON(200, gin.H{
			"success":          true,
			"fuzzyModeEnabled": *req.Enabled,
		})
	}
}

// GetCircuitBreaker 获取渠道级与 Key 级熔断机制开关状态。
func GetCircuitBreaker(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		enabled, modes := cfgManager.CircuitBreakerSnapshot()
		c.JSON(200, gin.H{
			"circuitBreakerEnabled":    enabled,
			"circuitBreakerByProtocol": modes,
		})
	}
}

// SetCircuitBreaker 按协议切换熔断机制，保存后立即生效（读取方直接读配置快照）。
func SetCircuitBreaker(cfgManager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Enabled  *bool   `json:"enabled"`
			Protocol *string `json:"protocol"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Enabled == nil {
			c.JSON(400, gin.H{"error": "必须提供 enabled 布尔值"})
			return
		}

		var err error
		switch {
		case req.Protocol == nil:
			err = cfgManager.SetCircuitBreakerEnabled(*req.Enabled)
		case slices.Contains(config.ChannelKinds(), *req.Protocol):
			err = cfgManager.SetCircuitBreakerForProtocol(*req.Protocol, *req.Enabled)
		default:
			c.JSON(400, gin.H{"error": "不支持的渠道协议"})
			return
		}
		if err != nil {
			common.WriteSaveError(c, "保存熔断机制设置失败", err)
			return
		}

		c.JSON(200, gin.H{
			"success":               true,
			"circuitBreakerEnabled": *req.Enabled,
		})
	}
}

// GetClientDisguise 获取 Messages 与 Responses 的客户端伪装状态及生效版本。
func GetClientDisguise(cfgManager *config.ConfigManager, syncer *clients.DisguiseSyncer) gin.HandlerFunc {
	return func(c *gin.Context) {
		if syncer == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "版本同步任务未初始化"})
			return
		}
		effClaude, effCodex, effAntigravity, effOpenCode, latClaude, latCodex, latAntigravity, latOpenCode := upstreamreq.GetEffectiveDisguiseVersions()
		status := syncer.Status()
		identities := cfgManager.ClientDisguiseByProtocolSnapshot()
		c.JSON(http.StatusOK, gin.H{
			"identitiesByProtocol":        identities,
			"effectiveClaudeVersion":      effClaude,
			"effectiveCodexVersion":       effCodex,
			"effectiveAntigravityVersion": effAntigravity,
			"effectiveOpenCodeVersion":    effOpenCode,
			"latestClaudeVersion":         latClaude,
			"latestCodexVersion":          latCodex,
			"latestAntigravityVersion":    latAntigravity,
			"latestOpenCodeVersion":       latOpenCode,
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

		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的请求参数"})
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
