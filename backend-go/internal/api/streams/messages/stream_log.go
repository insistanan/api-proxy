// 本文件负责流式响应结束时的收尾：logStreamCompletion 输出完成/事件统计日志、
// 把上游原始 usage 组装成 *types.Usage 返回；
// logPartialResponse 处理上游中断时的部分内容日志；logSynthesizedContent 保存
// StreamSynthesizer 的合成文本（合成不可用时回退打印原始 LogBuffer）。
package messages

import (
	"context"
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
)

// logStreamCompletion 记录流完成日志
func logStreamCompletion(c *common.Context, ctx *Context, envCfg *config.EnvConfig, startTime time.Time) *types.Usage {
	if envCfg.Current().EnableResponseLogs {
		log.Printf("[Messages-Stream] 流式响应完成: %dms", time.Since(startTime).Milliseconds())
	}

	// SSE 事件统计日志
	if envCfg.SSEDebugLevel == "full" || envCfg.SSEDebugLevel == "summary" {
		blockTypeSummary := make(map[string]int)
		for _, bt := range ctx.ContentBlockTypes {
			blockTypeSummary[bt]++
		}
		log.Printf("[Messages-Stream-Summary] 总事件数=%d, content_blocks=%d, 类型分布=%v",
			ctx.EventCount, ctx.ContentBlockCount, blockTypeSummary)
	}

	if envCfg.Current().EnableResponseLogs {
		logSynthesizedContent(c, ctx, envCfg.ShouldLog("debug"))
	}

	// 指标使用上游原始快照。CollectedUsage 可能已经包含客户端补全，
	// 只能用于客户端事件处理，不能污染计费、熔断和性能画像。
	return ctx.upstreamUsageSnapshot()
}

func (ctx *Context) upstreamUsageSnapshot() *types.Usage {
	var usage *types.Usage
	hasUsageData := ctx.UpstreamUsage.InputTokens > 0 ||
		ctx.UpstreamUsage.OutputTokens > 0 ||
		ctx.UpstreamUsage.CacheCreationInputTokens > 0 ||
		ctx.UpstreamUsage.CacheReadInputTokens > 0 ||
		ctx.UpstreamUsage.CacheCreation5mInputTokens > 0 ||
		ctx.UpstreamUsage.CacheCreation1hInputTokens > 0
	if hasUsageData || len(ctx.UpstreamUsage.Iterations) > 0 {
		// 有 iterations 时 BillingUsage 按迭代汇总，顶层总量不适用，InputTotalTokens 随之为 0。
		usage = &types.Usage{
			Iterations:                 ctx.UpstreamUsage.Iterations,
			InputTotalTokens:           ctx.UpstreamUsage.InputTotalTokens,
			InputTokens:                ctx.UpstreamUsage.InputTokens,
			OutputTokens:               ctx.UpstreamUsage.OutputTokens,
			CacheCreationInputTokens:   ctx.UpstreamUsage.CacheCreationInputTokens,
			CacheReadInputTokens:       ctx.UpstreamUsage.CacheReadInputTokens,
			CacheCreation5mInputTokens: ctx.UpstreamUsage.CacheCreation5mInputTokens,
			CacheCreation1hInputTokens: ctx.UpstreamUsage.CacheCreation1hInputTokens,
			CacheTTL:                   ctx.UpstreamUsage.CacheTTL,
		}
	}
	return tokenusage.BillingUsage(usage)
}

// logPartialResponse 记录部分响应日志
func logPartialResponse(c *common.Context, ctx *Context, envCfg *config.EnvConfig) {
	if envCfg.Current().EnableResponseLogs {
		logSynthesizedContent(c, ctx, envCfg.ShouldLog("debug"))
	}
}

// logSynthesizedContent 记录合成内容
func logSynthesizedContent(c *common.Context, ctx *Context, debug bool) {
	requestCtx := context.Background()
	if c != nil && c.Request != nil {
		requestCtx = c.Request.Context()
	}
	if ctx.Synthesizer != nil {
		content := ctx.Synthesizer.GetSynthesizedContent()
		if content != "" && !ctx.Synthesizer.IsParseFailed() {
			trimmed := strings.TrimSpace(content)

			// 仅在“明显是 JSON 续写”的情况下拼接预置前缀，避免出现 "{OK" 这类误导日志
			if ctx.LogPrefillText == "{" && !strings.HasPrefix(strings.TrimLeft(trimmed, " \t\r\n"), "{") {
				left := strings.TrimLeft(trimmed, " \t\r\n")
				if strings.HasPrefix(left, "\"") {
					trimmed = ctx.LogPrefillText + trimmed
				}
			}

			if debug {
				log.Printf("[Messages-Stream] requestId=%s attemptId=%s 合成正文=%d 字节；正文见结构化日志", logger.RequestIDFromContext(requestCtx), logger.AttemptIDFromContext(requestCtx), len(strings.TrimSpace(trimmed)))
			}
			if c != nil {
				logger.RecordStreamSynth(c.Request.Context(), "Messages", strings.TrimSpace(trimmed), ctx.Synthesizer.Truncated())
			}
			return
		}
	}
	if ctx.LogBuffer.Len() > 0 {
		raw := ctx.LogBuffer.String()
		if debug {
			log.Printf("[Messages-Stream] requestId=%s attemptId=%s 原始流=%d 字节；内容见结构化日志", logger.RequestIDFromContext(requestCtx), logger.AttemptIDFromContext(requestCtx), len(raw))
		}
		if c != nil {
			logger.RecordStreamSynth(c.Request.Context(), "Messages", raw, ctx.LogBuffer.Truncated)
		}
	}
}
