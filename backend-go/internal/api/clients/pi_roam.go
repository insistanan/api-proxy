package clients

import (
	"context"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

func RegisterPiRoamRoutes(api common.Router, service *clients.PiRoamAPI) {
	api.Get("/settings/pi-roam", readClientData(service.Status, respondClientOperationError))
	api.Get("/settings/pi-roam/instances/{pi}/providers", readOperation(func(c *common.Context) (any, error) {
		return service.ListProviders(c.Param("pi"))
	}))
	api.Post("/settings/pi-roam/instances/{pi}/providers", piRoamInstanceOperation("请求体无效", service.CreateProvider))
	api.Get("/settings/pi-roam/instances/{pi}/providers/{id}", readOperation(func(c *common.Context) (any, error) {
		return service.GetProvider(c.Param("pi"), c.Param("id"))
	}))
	api.Put("/settings/pi-roam/instances/{pi}/providers/{id}", piRoamProviderOperation(service.UpdateProvider))
	api.Delete("/settings/pi-roam/instances/{pi}/providers/{id}", piRoamProviderOperation(service.DeleteProvider))
	api.Post("/settings/pi-roam/instances/{pi}/validate", bodyOperation(
		map[string]any{"valid": false, "errors": []string{"请求体无效"}},
		func(c *common.Context, req clients.ValidatePiRoamProviderRequest) (any, error) {
			return service.ValidateProvider(c.Param("pi"), req)
		},
	))
	api.Post("/settings/pi-roam/instances/{pi}/providers/{id}/discover-models", piRoamProviderOperation(service.DiscoverModels))
	api.Post("/settings/pi-roam/instances/{pi}/providers/{id}/test", piRoamProviderOperation(service.TestProvider))
}

func piRoamInstanceOperation[T any](invalid string, run func(context.Context, string, T) (any, error)) http.HandlerFunc {
	return bodyOperation(map[string]any{"error": invalid}, func(c *common.Context, req T) (any, error) {
		return run(c.Request.Context(), c.Param("pi"), req)
	})
}

func piRoamProviderOperation[T any](run func(context.Context, string, string, T) (any, error)) http.HandlerFunc {
	return bodyOperation(map[string]any{"error": "请求体无效"}, func(c *common.Context, req T) (any, error) {
		return run(c.Request.Context(), c.Param("pi"), c.Param("id"), req)
	})
}
