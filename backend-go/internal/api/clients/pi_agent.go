package clients

import (
	"context"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func RegisterPiAgentRoutes(api *gin.RouterGroup, service *clients.PiAgentAPI) {
	group := api.Group("/settings/pi-agent")
	group.GET("", readClientData(service.Status, respondClientOperationError))
	group.GET("/providers", readClientData(service.ListProviders, respondClientOperationError))
	group.POST("/providers", contextOperation("请求体无效", service.CreateProvider))
	group.GET("/providers/:id", readOperation(func(c *gin.Context) (any, error) {
		return service.GetProvider(c.Param("id"))
	}))
	group.PUT("/providers/:id", piAgentProviderOperation(service.UpdateProvider))
	group.DELETE("/providers/:id", piAgentProviderOperation(service.DeleteProvider))
	group.POST("/validate", bodyOperation(
		gin.H{"valid": false, "errors": []string{"请求体无效"}},
		func(_ *gin.Context, req clients.ValidatePiAgentProviderRequest) (any, error) {
			return service.ValidateProvider(req)
		},
	))
	group.POST("/providers/:id/discover-models", piAgentProviderOperation(service.DiscoverModels))
	group.POST("/providers/:id/test", piAgentProviderOperation(service.TestProvider))
	group.GET("/model-settings", readClientData(service.GetModelSettings, respondClientOperationError))
	group.PATCH("/model-settings", contextOperation("请求体无效", service.UpdateModelSettings))
}

func piAgentProviderOperation[T any](run func(context.Context, string, T) (any, error)) gin.HandlerFunc {
	return bodyOperation(gin.H{"error": "请求体无效"}, func(c *gin.Context, req T) (any, error) {
		return run(c.Request.Context(), c.Param("id"), req)
	})
}
