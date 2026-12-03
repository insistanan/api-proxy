package common

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
	"net/http"
	"time"
)

type ProtocolSpec struct {
	Kind    scheduler.ChannelKind
	LogName string // 日志前缀，如 "Messages" / "Chat"

	// HookPipeline 可选：请求前/请求时/请求后公共管道。请求前 Hook 会在
	// 最终上游载荷生成后、Vision 处理前后执行，既避免原文先进入图片理解层，
	// 也会检查图片理解层新生成的文本。
	HookPipeline *pipeline.Pipeline

	// AllowContentPolicyChannelFailover 仅多渠道分派生效：内容审核错误时
	// 跨渠道转移（不计入渠道故障）。单渠道保持按 Key 分类。
	AllowContentPolicyChannelFailover bool

	// PreRoute 可选：协议特有的前置路由（如 chat 的 modelcatalog 路由）。
	// 返回 true 表示请求已被处理，主流程应直接返回。
	PreRoute func(c *gin.Context, body []byte, model string, conversationID string, startTime time.Time) bool

	// ParseRequest 解析请求体，返回本次请求的模型名、是否流式、提示词列表。
	// 解析失败时应自行写出 4xx 响应并返回 ok=false。
	ParseRequest func(c *gin.Context, body []byte) (model string, stream bool, prompts []string, ok bool)

	// BuildUpstreamRequest 构造发往上游的 http.Request（含协议特有的请求体清洗/模型映射）。
	BuildUpstreamRequest func(c *gin.Context, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error)

	// HandleSuccess 处理上游 2xx 响应（含流式与非流式分派）。
	HandleSuccess func(c *gin.Context, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error)

	// RequestTimeoutOverride 可按原始请求覆盖普通上游请求超时。
	// 生图任务通常比对话请求耗时更长，返回 0 表示沿用 EnvConfig.RequestTimeout。
	RequestTimeoutOverride func(body []byte) time.Duration

	// HandleAllFailed 可选：所有渠道都失败时的错误响应格式。
	// 若为 nil，使用默认 HandleAllChannelsFailed（gin.H 格式）。
	// Gemini 协议需要覆盖此选项以返回 types.GeminiError 格式。
	HandleAllFailed func(c *gin.Context, failoverErr *proxycore.FailoverError, lastError error)

	// HandleAllKeysFailed 可选：单渠道模式下所有 Key 都失败时的错误响应格式。
	// 若为 nil，使用默认 HandleAllKeysFailed（gin.H 格式）。
	HandleAllKeysFailed func(c *gin.Context, fuzzyMode bool, failoverErr *proxycore.FailoverError, lastError error)
}
