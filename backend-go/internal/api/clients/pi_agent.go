package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

type PiAgentAPI struct{ service *clients.PiAgentAPI }

func NewPiAgentAPI(service *clients.PiAgentAPI) *PiAgentAPI { return &PiAgentAPI{service: service} }

func (api *PiAgentAPI) Status() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.Status()
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) ListProviders() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.ListProviders()
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) GetProvider() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.GetProvider(c.Param("id"))
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) CreateProvider() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.CreatePiAgentProviderRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "请求体无效"})
			return
		}
		result, err := api.service.CreateProvider(c.Request.Context(), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) UpdateProvider() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.UpdatePiAgentProviderRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "请求体无效"})
			return
		}
		result, err := api.service.UpdateProvider(c.Request.Context(), c.Param("id"), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) DeleteProvider() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.DeletePiAgentProviderRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "请求体无效"})
			return
		}
		result, err := api.service.DeleteProvider(c.Request.Context(), c.Param("id"), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) ValidateProvider() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.ValidatePiAgentProviderRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"valid": false, "errors": []string{"请求体无效"}})
			return
		}
		result, err := api.service.ValidateProvider(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) DiscoverModels() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.PiAgentProbeRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "请求体无效"})
			return
		}
		result, err := api.service.DiscoverModels(c.Request.Context(), c.Param("id"), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) TestProvider() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.PiAgentProbeRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "请求体无效"})
			return
		}
		result, err := api.service.TestProvider(c.Request.Context(), c.Param("id"), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) GetModelSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.GetModelSettings()
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *PiAgentAPI) UpdateModelSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.UpdatePiAgentModelSettingsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "请求体无效"})
			return
		}
		result, err := api.service.UpdateModelSettings(c.Request.Context(), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}
