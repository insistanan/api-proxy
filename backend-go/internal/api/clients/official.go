package clients

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/clients"
	official "insistanan/api-proxy/internal/clients/officialskills"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func localDefaults(env *config.EnvConfig, cfg *config.ConfigManager) (official.Local, error) {
	current := env.Current()
	local := official.Local{Key: current.ProxyAccessKey, Models: []string{}}
	if current.Port > 0 {
		local.URL = fmt.Sprintf("http://localhost:%d", current.Port)
	}
	if root, err := config.WorkspaceRoot(); err == nil && root != "" {
		local.ResearchDir = filepath.Join(root, "Research")
	}
	models, err := modelcatalog.ModelsForKind(cfg, "images")
	if err != nil {
		return local, err
	}
	for _, m := range models.Data {
		local.Models = append(local.Models, m.ID)
	}
	return local, nil
}

func RefreshOfficial(env *config.EnvConfig, cfg *config.ConfigManager) {
	if local, err := localDefaults(env, cfg); err != nil {
		log.Printf("[内置技能-连接] 读取本机设置失败: %v", err)
	} else if err := official.EnsureLocalConnection(local, cfg); err != nil {
		log.Printf("[内置技能-连接] 同步连接文件失败，请在设置中重新保存: %v", err)
	}
}

// RegisterOfficialProxyConfig 注册代理鉴权下的内置技能业务配置只读接口（/v1/official-skills/:id/config）。
// 仅返回业务参数，不包含连接密钥或宿主机路径。
func RegisterOfficialProxyConfig(r gin.IRoutes, env *config.EnvConfig, cfg *config.ConfigManager) {
	r.GET("/v1/official-skills/:id/config", middleware.ProxyAuthMiddleware(env), func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		settings := cfg.GetOfficialSkillsSettings()
		switch c.Param("id") {
		case "generate-image":
			c.JSON(http.StatusOK, settings.GenerateImage)
		case "web-research":
			c.JSON(http.StatusOK, settings.WebResearch)
		default:
			c.JSON(http.StatusNotFound, gin.H{"error": "未知内置技能"})
		}
	})
}

func RegisterOfficial(api *gin.RouterGroup, service *clients.SkillsAPI, env *config.EnvConfig, cfg *config.ConfigManager) {
	g := api.Group("/skills", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	g.POST("/official/:id/check", officialEditOperation(env, cfg, func(c *gin.Context, id string, local official.Local, input official.Edit) (any, error) {
		p, _, err := official.Resolve(id, local, cfg.GetOfficialSkillsSettings(), input)
		if err != nil {
			return nil, err
		}
		return checkOfficial(c.Request.Context(), id, p)
	}))
	g.GET("/official", readClientData(service.OfficialList, respondClientOperationError))
	g.GET("/connection-defaults", readOperation(func(c *gin.Context) (any, error) {
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		return gin.H{
			"url": local.URL, "hasKey": local.Key != "", "researchDir": local.ResearchDir,
			"models": local.Models, "defaultImageModel": official.DefaultImageModel,
		}, nil
	}))
	g.GET("/official/:id/settings", readOperation(func(c *gin.Context) (any, error) {
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		return official.View(c.Param("id"), local, cfg.GetOfficialSkillsSettings())
	}))
	g.PUT("/official/:id/settings", officialEditOperation(env, cfg, func(_ *gin.Context, id string, local official.Local, input official.Edit) (any, error) {
		return official.Save(id, local, cfg, input)
	}))
	g.POST("/official/install", requestOperation("请选择技能和客户端", func(req clients.OfficialInstall) (any, error) {
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		if err := official.EnsureLocalConnection(local, cfg); err != nil {
			return nil, err
		}
		return service.InstallOfficial(req)
	}))
}

func officialEditOperation(env *config.EnvConfig, cfg *config.ConfigManager, run func(*gin.Context, string, official.Local, official.Edit) (any, error)) gin.HandlerFunc {
	return readOperation(func(c *gin.Context) (any, error) {
		var input official.Edit
		if err := c.ShouldBindJSON(&input); err != nil {
			return nil, errors.New("技能设置格式不正确")
		}
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		return run(c, c.Param("id"), local, input)
	})
}
