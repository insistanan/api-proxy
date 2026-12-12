package ai

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/management/aisearch"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func Channels(caller *llmgate.Caller) gin.HandlerFunc {
	return func(c *gin.Context) {
		if caller == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "全局 AI 服务未初始化"})
			return
		}
		options, err := caller.ConfiguredTextChannelOptions(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, options)
	}
}

func Search(caller *llmgate.Caller) gin.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(c *gin.Context) {
		if caller == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "全局 AI 服务未初始化"})
			return
		}
		global := caller.CfgManager.GetGlobalAISettings()
		if !global.Enabled {
			c.JSON(http.StatusConflict, gin.H{"error": "请先在设置中启用全局 AI 并选择默认渠道"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
		var req aisearch.Request
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 AI 搜索参数，请求不能超过 8 MiB"})
			return
		}
		if err := aisearch.Validate(req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		req.Query = sensitive.RedactAuditText(req.Query)
		for index := range req.Items {
			item := &req.Items[index]
			item.Title = sensitive.RedactAuditText(item.Title)
			item.Content = sensitive.RedactAuditText(item.Content)
			item.Group = sensitive.RedactAuditText(item.Group)
			item.Category = sensitive.RedactAuditText(item.Category)
			for tag := range item.Tags {
				item.Tags[tag] = sensitive.RedactAuditText(item.Tags[tag])
			}
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "AI 搜索正在处理其他请求，请稍后重试"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Minute)
		defer cancel()
		response, err := aisearch.Search(ctx, req, func(ctx context.Context, system, input string) (string, error) {
			searchCaller := *caller
			searchCaller.TimeoutSecs = 90
			result, err := searchCaller.CallGlobal(ctx, global, llmgate.Prompt{
				System: system, Messages: []llmgate.PromptMessage{{Role: "user", Content: input}},
				Metadata: llmgate.CallMetadata{APIType: "ai_search"}, MaxTokens: 4096,
			})
			if err != nil {
				return "", err
			}
			if result.StopReason == "max_tokens" {
				return "", fmt.Errorf("模型达到输出上限，请缩小搜索范围")
			}
			return result.Text, nil
		})
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, response)
	}
}
