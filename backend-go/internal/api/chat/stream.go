package chat

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func handleStreamSuccess(c *gin.Context, resp *http.Response, envCfg *config.EnvConfig, startTime time.Time) (usage *types.Usage, resultErr error) {
	defer func() { resultErr = common.ReportStreamFailure(c, "chat", resultErr) }()
	envCfg = common.RequestLogEnv(c, envCfg)
	if envCfg.Current().EnableResponseLogs {
		responseTime := time.Since(startTime).Milliseconds()
		log.Printf("[Chat-Stream] Chat 流式响应开始: %dms, 状态: %d", responseTime, resp.StatusCode)
	}

	upstreamreq.ForwardResponseHeaders(resp.Header, c.Writer)
	common.SetSSEHeaders(c)
	c.Status(resp.StatusCode)

	closeUpstream, err := common.OpenUpstreamStream(c, resp, "Chat")
	if err != nil {
		return nil, err
	}
	defer closeUpstream()

	reader := codec.NewSSEEventReader(c.Request.Context(), resp.Body)
	safety := common.SafetyContext(c)
	var streamUsage *types.Usage
	completion := chatStreamCompletion{choices: make(map[int]bool)}

	for reader.Scan() {
		if err := pipeline.AttachedStreamVetoError(safety); err != nil {
			return streamUsage, err
		}
		event := reader.Event()
		line, err := reader.DataLine()
		if err != nil {
			return streamUsage, err
		}
		if usage := extractChatUsageFromSSELine(line); usage != nil {
			streamUsage = mergeChatUsage(streamUsage, usage)
		}
		if err := completion.consume(line); err != nil {
			return streamUsage, err
		}
		texts, toolArguments := extractChatStreamSafetyFragments(line)
		for _, text := range texts {
			if err := pipeline.FeedAttachedStreamTextForKey(safety, text.key, text.fragment); err != nil {
				return streamUsage, err
			}
		}
		for _, toolArgument := range toolArguments {
			if err := pipeline.FeedAttachedStreamToolArgumentsForKey(safety, toolArgument.key, toolArgument.fragment, toolArgument.name); err != nil {
				return streamUsage, err
			}
		}
		if err := common.DeliverRestoredSSE(c, event.WithDataLine(line), "", line != ""); err != nil {
			return streamUsage, err
		}
		if completion.done {
			break
		}
	}
	return streamUsage, common.FinishUpstreamSSE(c, completion.completed(), reader.Err())
}

// chatStreamCompletion 跟踪透传 Chat 流的各个 choice，保留定稿后的 usage 尾包。
type chatStreamCompletion struct {
	choices map[int]bool
	done    bool
}

func (s *chatStreamCompletion) consume(line string) error {
	payload, isData := codec.ParseSSEDataLine(line)
	if !isData || payload == "" {
		return nil
	}
	if payload == codec.SSEDoneMarker {
		s.done = true
		return nil
	}
	var chunk struct {
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			Index        int    `json:"index"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return fmt.Errorf("解析 Chat SSE 数据失败: %w", err)
	}
	if strings.TrimSpace(payload) == "null" {
		return fmt.Errorf("上游 Chat SSE 数据不是 JSON 对象")
	}
	if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
		return fmt.Errorf("上游 Chat 流返回错误: %s", utils.TruncateErrorPayload(payload))
	}
	for _, choice := range chunk.Choices {
		finished := choice.FinishReason != "" && choice.FinishReason != "none" && choice.FinishReason != "null"
		s.choices[choice.Index] = s.choices[choice.Index] || finished
	}
	return nil
}

func (s *chatStreamCompletion) completed() bool {
	if len(s.choices) == 0 {
		return false
	}
	if s.done {
		return true
	}
	for _, finished := range s.choices {
		if !finished {
			return false
		}
	}
	return true
}

type chatStreamToolArgumentFragment struct {
	key      string
	fragment string
	name     string
}

func extractChatStreamSafetyFragments(line string) ([]chatStreamToolArgumentFragment, []chatStreamToolArgumentFragment) {
	payload, ok := codec.SSEDataJSON(strings.TrimSpace(line))
	if !ok {
		return nil, nil
	}
	var event map[string]interface{}
	if err := json.Unmarshal([]byte(payload), &event); err != nil {
		return nil, nil
	}
	choices, _ := event["choices"].([]interface{})
	texts := make([]chatStreamToolArgumentFragment, 0)
	toolArguments := make([]chatStreamToolArgumentFragment, 0)
	for choiceOffset, choice := range choices {
		choiceMap, _ := choice.(map[string]interface{})
		choiceKey := streamFragmentKeyPart(choiceMap["index"], choiceOffset)
		delta, _ := choiceMap["delta"].(map[string]interface{})
		if content, _ := delta["content"].(string); content != "" {
			texts = append(texts, chatStreamToolArgumentFragment{key: "chat.choice." + choiceKey + ".", fragment: content})
		}
		toolCalls, _ := delta["tool_calls"].([]interface{})
		for toolOffset, toolCall := range toolCalls {
			callMap, _ := toolCall.(map[string]interface{})
			function, _ := callMap["function"].(map[string]interface{})
			arguments, _ := function["arguments"].(string)
			name, _ := function["name"].(string)
			if arguments != "" || name != "" {
				toolKey := streamFragmentKeyPart(callMap["index"], toolOffset)
				toolArguments = append(toolArguments, chatStreamToolArgumentFragment{
					key:      fmt.Sprintf("chat.choice.%s.tool.%s", choiceKey, toolKey),
					fragment: arguments,
					name:     name,
				})
			}
		}
		if functionCall, ok := delta["function_call"].(map[string]interface{}); ok {
			arguments, _ := functionCall["arguments"].(string)
			name, _ := functionCall["name"].(string)
			if arguments != "" || name != "" {
				toolArguments = append(toolArguments, chatStreamToolArgumentFragment{
					key:      fmt.Sprintf("chat.choice.%s.function_call", choiceKey),
					fragment: arguments,
					name:     name,
				})
			}
		}
	}
	return texts, toolArguments
}

func streamFragmentKeyPart(value interface{}, fallback int) string {
	if value != nil {
		if key := strings.TrimSpace(fmt.Sprint(value)); key != "" {
			return key
		}
	}
	return fmt.Sprintf("%d", fallback)
}
