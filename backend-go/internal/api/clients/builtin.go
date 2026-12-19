package clients

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/builtinskills"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func localDefaults(env *config.EnvConfig, cfg *config.ConfigManager) (builtinskills.Local, error) {
	current := env.Current()
	local := builtinskills.Local{Key: current.ProxyAccessKey, Models: []string{}}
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

func RefreshBuiltin(env *config.EnvConfig, cfg *config.ConfigManager) {
	if local, err := localDefaults(env, cfg); err != nil {
		log.Printf("[内置技能-连接] 读取本机设置失败: %v", err)
	} else if err := builtinskills.EnsureLocalConnection(local, cfg); err != nil {
		log.Printf("[内置技能-连接] 同步连接文件失败，请在设置中重新保存: %v", err)
	}
}

// RegisterBuiltinProxyConfig 注册代理鉴权下的内置技能业务配置只读接口。
// 提供新路径 /v1/builtin-skills/:id/config，同时保留 /v1/official-skills/:id/config 兼容已安装的旧版脚本。
func RegisterBuiltinProxyConfig(r gin.IRoutes, env *config.EnvConfig, cfg *config.ConfigManager) {
	handler := func(c *gin.Context) {
		common.NoStore(c)
		settings := cfg.GetOfficialSkillsSettings()
		switch c.Param("id") {
		case "generate-image":
			c.JSON(http.StatusOK, settings.GenerateImage)
		case "web-research":
			c.JSON(http.StatusOK, settings.WebResearch)
		default:
			c.JSON(http.StatusNotFound, gin.H{"error": "未知内置技能"})
		}
	}
	auth := middleware.ProxyAuthMiddleware(env)
	r.GET("/v1/builtin-skills/:id/config", auth, handler)
	r.GET("/v1/official-skills/:id/config", auth, handler)
}

func RegisterBuiltin(api *gin.RouterGroup, service *clients.SkillsAPI, env *config.EnvConfig, cfg *config.ConfigManager) {
	g := api.Group("/skills", common.NoStore)
	g.POST("/builtin/:id/check", builtinEditOperation(env, cfg, func(c *gin.Context, id string, local builtinskills.Local, input builtinskills.Edit) (any, error) {
		p, _, err := builtinskills.Resolve(id, local, cfg.GetOfficialSkillsSettings(), input)
		if err != nil {
			return nil, err
		}
		return checkBuiltin(c.Request.Context(), id, p)
	}))
	g.GET("/builtin", readClientData(service.BuiltinList, respondClientOperationError))
	g.GET("/connection-defaults", readOperation(func(c *gin.Context) (any, error) {
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		return gin.H{
			"url": local.URL, "hasKey": local.Key != "", "researchDir": local.ResearchDir,
			"models": local.Models, "defaultImageModel": builtinskills.DefaultImageModel,
		}, nil
	}))
	g.GET("/builtin/:id/settings", readOperation(func(c *gin.Context) (any, error) {
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		return builtinskills.View(c.Param("id"), local, cfg.GetOfficialSkillsSettings())
	}))
	g.PUT("/builtin/:id/settings", builtinEditOperation(env, cfg, func(_ *gin.Context, id string, local builtinskills.Local, input builtinskills.Edit) (any, error) {
		return builtinskills.Save(id, local, cfg, input)
	}))
	g.POST("/builtin/install", requestOperation("请选择技能和客户端", func(req clients.BuiltinInstall) (any, error) {
		// 编排只使用同用户运行库，安装不依赖图片和研究技能的代理连接。
		if req.ID == "agent-orchestration" {
			return service.InstallBuiltin(req)
		}
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		if err := builtinskills.EnsureLocalConnection(local, cfg); err != nil {
			return nil, err
		}
		return service.InstallBuiltin(req)
	}))
}

func builtinEditOperation(env *config.EnvConfig, cfg *config.ConfigManager, run func(*gin.Context, string, builtinskills.Local, builtinskills.Edit) (any, error)) gin.HandlerFunc {
	return readOperation(func(c *gin.Context) (any, error) {
		var input builtinskills.Edit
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
