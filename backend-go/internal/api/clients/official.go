package clients

import (
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
	official "insistanan/api-proxy/internal/clients/officialskills"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"log"
	"path/filepath"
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
		log.Printf("[官方技能-连接] 读取本机设置失败: %v", err)
	} else {
		for _, p := range official.Catalog {
			if err := official.Refresh(p.ID, local); err != nil {
				log.Printf("[官方技能-连接] %s 更新失败，请在设置中重新保存: %v", p.ID, err)
			}
		}
	}
}

func RegisterOfficial(api *gin.RouterGroup, service *clients.SkillsAPI, env *config.EnvConfig, cfg *config.ConfigManager) {
	g := api.Group("/skills", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	g.POST("/official/:id/check", officialEditOperation(env, cfg, func(c *gin.Context, id string, local official.Local, input official.Edit) (any, error) {
		p, _, err := official.Resolve(id, local, input)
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
		return official.View(c.Param("id"), local)
	}))
	g.PUT("/official/:id/settings", officialEditOperation(env, cfg, func(_ *gin.Context, id string, local official.Local, input official.Edit) (any, error) {
		if err := official.Save(id, local, input); err != nil {
			return nil, err
		}
		return official.View(id, local)
	}))
	g.POST("/official/install", requestOperation("请选择技能和客户端", func(req clients.OfficialInstall) (any, error) {
		local, err := localDefaults(env, cfg)
		if err != nil {
			return nil, err
		}
		view, err := official.View(req.ID, local)
		if err != nil {
			return nil, err
		}
		if view.Local {
			if err := official.Save(req.ID, local, view); err != nil {
				return nil, err
			}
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
