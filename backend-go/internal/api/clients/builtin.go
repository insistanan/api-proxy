package clients

import (
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/builtinskills"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func localDefaults(env *config.EnvConfig) (builtinskills.Local, error) {
	root, err := config.WorkspaceRoot()
	if err != nil {
		return builtinskills.Local{}, err
	}
	local := builtinskills.Local{Key: env.AccessKey(), ResearchDir: filepath.Join(root, "Research")}
	if env.Port > 0 {
		local.URL = fmt.Sprintf("http://localhost:%d", env.Port)
	}
	return local, nil
}

func RefreshBuiltin(env *config.EnvConfig, cfg *config.ConfigManager) {
	if local, err := localDefaults(env); err != nil {
		log.Printf("[内置技能-连接] 读取本机设置失败: %v", err)
	} else if err := builtinskills.EnsureLocalConnection(local, cfg); err != nil {
		log.Printf("[内置技能-连接] 同步连接文件失败，请修正配置后重新初始化: %v", err)
	}
}

// RegisterBuiltinProxyConfig 注册代理鉴权下的内置技能业务配置只读接口。
// official-skills 路径仅供已安装的旧版脚本使用。
func RegisterBuiltinProxyConfig(r common.Router, env *config.EnvConfig, cfg *config.ConfigManager) {
	proxy := r.With(middleware.ProxyAuthMiddleware(env), common.NoStoreMiddleware)
	handler := common.Handle(func(c *common.Context) {
		settings := cfg.GetOfficialSkillsSettings()
		switch c.Param("id") {
		case "generate-image":
			c.JSON(http.StatusOK, settings.GenerateImage)
		case "web-research":
			c.JSON(http.StatusOK, settings.WebResearch)
		default:
			c.JSON(http.StatusNotFound, map[string]any{"error": "未知内置技能"})
		}
	})
	proxy.Get("/v1/builtin-skills/{id}/config", handler)
	proxy.Get("/v1/official-skills/{id}/config", handler)
}

func RegisterBuiltin(api common.Router, service *clients.SkillsAPI, env *config.EnvConfig, cfg *config.ConfigManager) {
	g := api.With(common.NoStoreMiddleware)
	g.Post("/skills/builtin/{id}/check", builtinEditOperation(env, func(c *common.Context, id string, local builtinskills.Local, input builtinskills.Edit) (any, error) {
		p, err := builtinskills.Resolve(id, local, cfg, input)
		if err != nil {
			return nil, err
		}
		return checkBuiltin(c.Request.Context(), id, p)
	}))
	g.Get("/skills/builtin", readClientData(service.BuiltinList, respondClientOperationError))
	g.Get("/skills/connection-defaults", readOperation(func(c *common.Context) (any, error) {
		local, err := localDefaults(env)
		if err != nil {
			return nil, err
		}
		catalog, err := modelcatalog.ModelsForKind(cfg, "images")
		if err != nil {
			return nil, err
		}
		models := make([]string, 0, len(catalog.Data))
		for _, model := range catalog.Data {
			models = append(models, model.ID)
		}
		return map[string]any{
			"url": local.URL, "hasKey": local.Key != "", "researchDir": local.ResearchDir,
			"models": models, "defaultImageModel": config.DefaultOfficialImageModel,
		}, nil
	}))
	g.Get("/skills/builtin/{id}/settings", readOperation(func(c *common.Context) (any, error) {
		local, err := localDefaults(env)
		if err != nil {
			return nil, err
		}
		return builtinskills.View(c.Param("id"), local, cfg)
	}))
	g.Put("/skills/builtin/{id}/settings", builtinEditOperation(env, func(_ *common.Context, id string, local builtinskills.Local, input builtinskills.Edit) (any, error) {
		return builtinskills.Save(id, local, cfg, input)
	}))
	g.Post("/skills/builtin/install", requestOperation("请选择技能和客户端", func(req clients.BuiltinInstall) (any, error) {
		// 编排只使用同用户运行库，安装不依赖图片和研究技能的代理连接。
		if req.ID == "agent-orchestration" {
			return service.InstallBuiltin(req)
		}
		local, err := localDefaults(env)
		if err != nil {
			return nil, err
		}
		if err := builtinskills.EnsureLocalConnection(local, cfg); err != nil {
			return nil, err
		}
		return service.InstallBuiltin(req)
	}))
}

func builtinEditOperation(env *config.EnvConfig, run func(*common.Context, string, builtinskills.Local, builtinskills.Edit) (any, error)) http.HandlerFunc {
	return bodyOperation(map[string]any{"error": "技能设置格式不正确"}, func(c *common.Context, input builtinskills.Edit) (any, error) {
		local, err := localDefaults(env)
		if err != nil {
			return nil, err
		}
		return run(c, c.Param("id"), local, input)
	})
}
