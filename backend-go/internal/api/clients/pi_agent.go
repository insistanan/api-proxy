package clients

import (
	"context"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

func RegisterPiAgentRoutes(api common.Router, service *clients.PiAgentAPI) {
	api.Get("/settings/pi-agent", readClientData(service.Status, respondClientOperationError))
	api.Get("/settings/pi-agent/providers", readClientData(service.ListProviders, respondClientOperationError))
	api.Post("/settings/pi-agent/providers", contextOperation("请求体无效", service.CreateProvider))
	api.Get("/settings/pi-agent/providers/{id}", readOperation(func(c *common.Context) (any, error) {
		return service.GetProvider(c.Param("id"))
	}))
	api.Put("/settings/pi-agent/providers/{id}", piAgentProviderOperation(service.UpdateProvider))
	api.Delete("/settings/pi-agent/providers/{id}", piAgentProviderOperation(service.DeleteProvider))
	api.Post("/settings/pi-agent/validate", bodyOperation(
		map[string]any{"valid": false, "errors": []string{"请求体无效"}},
		func(_ *common.Context, req clients.ValidatePiAgentProviderRequest) (any, error) {
			return service.ValidateProvider(req)
		},
	))
	api.Post("/settings/pi-agent/providers/{id}/discover-models", piAgentProviderOperation(service.DiscoverModels))
	api.Post("/settings/pi-agent/providers/{id}/test", piAgentProviderOperation(service.TestProvider))
	api.Get("/settings/pi-agent/model-settings", readClientData(service.GetModelSettings, respondClientOperationError))
	api.Patch("/settings/pi-agent/model-settings", contextOperation("请求体无效", service.UpdateModelSettings))
}

func piAgentProviderOperation[T any](run func(context.Context, string, T) (any, error)) http.HandlerFunc {
	return bodyOperation(map[string]any{"error": "请求体无效"}, func(c *common.Context, req T) (any, error) {
		return run(c.Request.Context(), c.Param("id"), req)
	})
}
