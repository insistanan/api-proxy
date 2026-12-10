package gemini

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// handleStreamSuccess 处理流式响应
func handleStreamSuccess(
	c *gin.Context,
	resp *http.Response,
	upstreamType string,
	envCfg *config.EnvConfig,
	startTime time.Time,
) (usage *types.Usage, resultErr error) {
	defer func() { resultErr = common.ReportStreamFailure(c, "gemini", resultErr) }()
	envCfg = common.RequestLogEnv(c, envCfg)
	// 设置 SSE 响应头
	common.SetSSEHeaders(c)

	closeUpstream, err := common.OpenUpstreamStream(c, resp, "Gemini")
	if err != nil {
		return nil, err
	}
	defer closeUpstream()

	var totalUsage *types.Usage

	switch upstreamType {
	case "gemini":
		totalUsage, err = streamGeminiToGemini(c, resp)
	case "claude", "openai", "responses":
		totalUsage, err = streamConvertedToGemini(c, resp, upstreamType)
	default:
		return nil, fmt.Errorf("Gemini 流式上游 serviceType %q 不支持", upstreamType)
	}

	if envCfg.Current().EnableResponseLogs {
		responseTime := time.Since(startTime).Milliseconds()
		log.Printf("[Gemini-Stream-Timing] 流式响应完成: %dms", responseTime)
	}

	return totalUsage, err
}

// streamGeminiToGemini Gemini 上游直接透传
func streamGeminiToGemini(c *gin.Context, resp *http.Response) (*types.Usage, error) {
	scanner := codec.NewSSEEventReader(c.Request.Context(), resp.Body)

	var totalUsage *types.Usage
	expectedCandidates := 1
	if request := common.RequestState(c).GeminiRequest; request != nil && request.GenerationConfig != nil && request.GenerationConfig.CandidateCount > 0 {
		expectedCandidates = request.GenerationConfig.CandidateCount
	}
	finishedCandidates := make(map[int]bool)
	completed := false

	for scanner.Scan() {
		if err := pipeline.AttachedStreamVetoError(common.SafetyContext(c)); err != nil {
			return totalUsage, err
		}
		line, err := scanner.DataLine()
		if err != nil {
			return totalUsage, err
		}
		if line == "" {
			if err := common.WriteStream(c.Writer, c.Writer, []byte(scanner.Event().Raw)); err != nil {
				return totalUsage, err
			}
			continue
		}
		payload, _ := codec.ParseSSEDataLine(line) // DataLine 已生成规范 data 行。
		if payload == codec.SSEDoneMarker {
			break
		}
		if payload == "" {
			continue
		}
		data, err := parseUpstreamStreamObject(payload)
		if err != nil {
			return totalUsage, err
		}
		if candidates, ok := data["candidates"].([]any); ok {
			kept := make([]any, 0, len(candidates))
			for _, raw := range candidates {
				candidate, ok := raw.(map[string]any)
				if !ok {
					return totalUsage, fmt.Errorf("Gemini candidate 必须是对象")
				}
				index, _ := candidate["index"].(float64)
				if !finishedCandidates[int(index)] {
					kept = append(kept, raw)
				}
			}
			if len(kept) != len(candidates) {
				data["candidates"] = kept
				encoded, err := json.Marshal(data)
				if err != nil {
					return totalUsage, err
				}
				payload, line = string(encoded), codec.SSEDataLinePrefix+string(encoded)
			}
		}
		var chunk types.GeminiStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return totalUsage, fmt.Errorf("解析 Gemini 流式数据失败: %w", err)
		}
		if usage := tokenusage.GeminiUsageFromMetadata(chunk.UsageMetadata); usage != nil {
			totalUsage = usage
		}
		if err := feedGeminiStreamChunk(c, &chunk); err != nil {
			return totalUsage, err
		}
		for _, candidate := range chunk.Candidates {
			i := candidate.Index
			finishedCandidates[i] = finishedCandidates[i] || candidate.FinishReason != ""
		}
		completed = len(finishedCandidates) >= expectedCandidates
		for _, finished := range finishedCandidates {
			completed = completed && finished
		}
		// 原生流交付先恢复 data 行，再补完整事件分隔。
		if err := common.DeliverRestoredSSE(c, line, "\n\n", true); err != nil {
			return totalUsage, err
		}
	}
	return totalUsage, common.FinishUpstreamSSE(c, completed, scanner.Err())
}

// parseUpstreamStreamObject 统一拒绝无效 JSON 和上游错误信封，避免各转换路径静默跳过。
func parseUpstreamStreamObject(payload string) (map[string]interface{}, error) {
	var object map[string]interface{}
	if err := json.Unmarshal([]byte(payload), &object); err != nil {
		return nil, fmt.Errorf("解析上游 SSE 数据失败: %w", err)
	}
	if object == nil {
		return nil, fmt.Errorf("上游 SSE 数据不是 JSON 对象")
	}
	if object["error"] != nil || object["type"] == "error" {
		return nil, fmt.Errorf("上游流返回错误: %s", utils.TruncateErrorPayload(payload))
	}
	return object, nil
}

func writeGeminiSSE(c *gin.Context, chunk types.GeminiStreamChunk) error {
	payload, err := json.Marshal(chunk)
	if err != nil {
		return err
	}
	return common.DeliverRestoredSSE(c, codec.SSEDataLinePrefix+string(payload)+"\n\n", "", true)
}

func feedGeminiStreamChunk(c *gin.Context, chunk *types.GeminiStreamChunk) error {
	if chunk == nil {
		return nil
	}
	for _, candidate := range chunk.Candidates {
		candidateIndex := candidate.Index
		branch := fmt.Sprintf("gemini.candidate.%d.", candidateIndex)
		if candidate.Content == nil {
			continue
		}
		for _, part := range candidate.Content.Parts {
			if err := pipeline.FeedAttachedStreamTextForKey(common.SafetyContext(c), branch, part.Text); err != nil {
				return err
			}
			if part.FunctionCall != nil {
				arguments, err := json.Marshal(part.FunctionCall.Args)
				if err != nil {
					return fmt.Errorf("序列化 Gemini 工具参数失败: %w", err)
				}
				id := part.FunctionCall.ID
				if id == "" {
					sequence := common.RequestState(c).GeminiToolSequence + 1
					common.RequestState(c).GeminiToolSequence = sequence
					id = fmt.Sprintf("part-%d", sequence)
				}
				key := fmt.Sprintf("gemini.candidate.%d.call.%s", candidateIndex, id)
				if err := pipeline.FeedAttachedStreamToolArgumentsSnapshot(common.SafetyContext(c), key, string(arguments), part.FunctionCall.Name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
