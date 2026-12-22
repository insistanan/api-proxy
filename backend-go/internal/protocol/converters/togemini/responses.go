package togemini

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

type responsesStreamState struct {
	calls          map[string]*contract.ToolCallBuffer
	emittedCalls   map[string]bool
	emittedText    bool
	emittedThought bool
	refused        bool
}

func newResponsesStreamState() *responsesStreamState {
	return &responsesStreamState{
		calls:        make(map[string]*contract.ToolCallBuffer),
		emittedCalls: make(map[string]bool),
	}
}

// ResponsesResponse 将 OpenAI Responses 非流式响应转换为 Gemini 格式。
func ResponsesResponse(body []byte) (*types.GeminiResponse, error) {
	root := gjson.ParseBytes(body)
	if err := contract.ResponseContentResult("responses", root); err != nil {
		return nil, err
	}
	status := root.Get("status").String()
	incompleteReason := root.Get("incomplete_details.reason").Str
	completion, err := contract.ResponsesCompletion(status, incompleteReason)
	if err != nil {
		return nil, contract.ResponseValidationError(codec.ErrInvalidResponse, err)
	}

	parts := []types.GeminiPart{}
	refused := false
	var itemErr error
	root.Get("output").ForEach(func(_, item gjson.Result) bool {
		itemParts, itemRefused, err := responsesOutputItemParts(item)
		if err != nil {
			itemErr = err
			return false
		}
		refused = refused || itemRefused
		parts = append(parts, itemParts...)
		return true
	})
	if itemErr != nil {
		return nil, contract.ResponseValidationError(codec.ErrInvalidResponse, itemErr)
	}

	finishReason := geminiFinishFromCompletion(completion)
	if refused {
		finishReason = "SAFETY"
	}

	return buildResponseWithUsageResult(parts, finishReason, root.Get("usage"))
}

func responsesOutputItemParts(item gjson.Result) ([]types.GeminiPart, bool, error) {
	var parts []types.GeminiPart
	refused := false
	switch item.Get("type").String() {
	case "reasoning":
		if text := extractResponsesReasoning(item); text != "" {
			parts = append(parts, types.GeminiPart{Text: text, Thought: true})
		}
	case "message":
		for _, block := range item.Get("content").Array() {
			switch block.Get("type").String() {
			case "refusal":
				refused = true
				if text := block.Get("refusal").String(); text != "" {
					parts = append(parts, types.GeminiPart{Text: text})
				}
			case "text", "output_text", "input_text":
				if text := block.Get("text").String(); text != "" {
					parts = append(parts, types.GeminiPart{Text: text})
				}
			}
		}
	case "function_call", "custom_tool_call":
		call, err := responsesItemToFunctionCall(item, nil)
		if err != nil {
			return nil, false, err
		}
		parts = append(parts, types.GeminiPart{FunctionCall: call})
	}
	return parts, refused, nil
}

func responsesItemToFunctionCall(item gjson.Result, stored *contract.ToolCallBuffer) (*types.GeminiFunctionCall, error) {
	name := item.Get("name").String()
	callID := item.Get("call_id").String()
	custom := item.Get("type").String() == "custom_tool_call"
	field := "arguments"
	if custom {
		field = "input"
	}
	arguments := item.Get(field).String()
	if stored != nil {
		if name == "" {
			name = stored.Name
		}
		if name == "" {
			return nil, fmt.Errorf("上游 Responses 工具调用缺少名称")
		}
		if callID == "" {
			callID = stored.CallID
		}
		if arguments == "" {
			arguments = stored.Arguments.String()
		}
	}
	if callID == "" {
		callID = responsesIDFromItem(item)
	}
	if custom {
		return &types.GeminiFunctionCall{ID: callID, Name: name, Args: map[string]interface{}{"input": arguments}}, nil
	}
	args, err := contract.Arguments(arguments, callID)
	if err != nil {
		return nil, err
	}
	return &types.GeminiFunctionCall{ID: callID, Name: name, Args: args}, nil
}

func responsesIDFromItem(item gjson.Result) string {
	return strings.TrimPrefix(strings.TrimPrefix(item.Get("id").String(), "fc_"), "ctc_")
}

func extractResponsesReasoning(item gjson.Result) string {
	var texts []string
	for _, field := range []string{"summary", "content"} {
		for _, entry := range item.Get(field).Array() {
			if text := entry.Get("text").String(); text != "" {
				texts = append(texts, text)
			}
		}
	}
	if len(texts) == 0 {
		if text := item.Get("text").String(); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n")
}

func geminiFinishFromCompletion(completion contract.Completion) string {
	switch completion.Reason {
	case "max_output_tokens":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func (s *Stream) feedResponses(root gjson.Result, payload []byte) ([]types.GeminiStreamChunk, error) {
	if s.responses == nil {
		s.responses = newResponsesStreamState()
	}
	if err := contract.ResponseContentResult("responses", root); err != nil {
		return nil, err
	}
	eventType := root.Get("type").String()
	if eventType == "response.failed" || root.Get("response.status").String() == "failed" {
		return nil, codec.FailedEvent("上游流返回错误: ", string(payload))
	}

	var chunks []types.GeminiStreamChunk
	var parts []types.GeminiPart

	usage := root.Get("response.usage")
	if !usage.Exists() || usage.Type == gjson.Null {
		usage = root.Get("usage")
	}
	if usage.Exists() && usage.Type != gjson.Null {
		metadata, err := s.updateUsage(usage)
		if err != nil {
			return nil, err
		}
		if metadata != nil {
			chunks = append(chunks, types.GeminiStreamChunk{UsageMetadata: metadata})
		}
	}

	switch eventType {
	case "response.output_text.delta", "response.refusal.delta":
		s.responses.refused = s.responses.refused || eventType == "response.refusal.delta"
		if text := root.Get("delta").String(); text != "" {
			s.responses.emittedText = true
			parts = append(parts, types.GeminiPart{Text: text})
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if text := root.Get("delta").String(); text != "" {
			s.responses.emittedThought = true
			parts = append(parts, types.GeminiPart{Text: text, Thought: true})
		}
	case "response.output_item.added":
		item := root.Get("item")
		if itemType := item.Get("type").String(); itemType == "function_call" || itemType == "custom_tool_call" {
			key := responsesCallKey(item, root)
			call := s.ensureResponsesCall(key)
			id := item.Get("call_id").String()
			if id == "" && call.CallID == "" {
				id = responsesIDFromItem(item)
			}
			call.SetIdentity(id, item.Get("name").String())
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		key := responsesCallKey(root.Get("item"), root)
		call := s.ensureResponsesCall(key)
		call.Arguments.WriteString(root.Get("delta").String())
	case "response.output_item.done", "response.completed", "response.incomplete":
		terminal := eventType != "response.output_item.done"
		items := root.Get("response.output").Array()
		stopReason := s.stopReason
		if terminal {
			completion, err := contract.ResponsesCompletion(strings.TrimPrefix(eventType, "response."), root.Get("response.incomplete_details.reason").Str)
			if err != nil {
				return nil, contract.ResponseValidationError(codec.ErrInvalidEvent, err)
			}
			stopReason = geminiFinishFromCompletion(completion)
		} else {
			items = []gjson.Result{root.Get("item")}
		}
		// 工具结束事件与响应终态共用去重；仅在终态补充未增量发送的正文与思考。
		for _, item := range items {
			itemType := item.Get("type").String()
			switch itemType {
			case "function_call", "custom_tool_call":
				key := responsesCallKey(item, root)
				if !s.responses.emittedCalls[key] {
					call, err := s.finishResponsesCall(key, item)
					if err != nil {
						return nil, fmt.Errorf("%w: %w", codec.ErrInvalidEvent, err)
					}
					parts = append(parts, types.GeminiPart{FunctionCall: call})
				}
			case "message", "reasoning":
				if !terminal || itemType == "message" && s.responses.emittedText || itemType == "reasoning" && s.responses.emittedThought {
					continue
				}
				itemParts, itemRefused, err := responsesOutputItemParts(item)
				if err != nil {
					return nil, err
				}
				s.responses.refused = s.responses.refused || itemRefused
				parts = append(parts, itemParts...)
			}
		}
		if terminal {
			s.stopReason = stopReason
			if s.responses.refused {
				s.stopReason = "SAFETY"
			}
			s.terminated = true
		}
	}

	if len(parts) > 0 {
		chunks = append(chunks, contentChunk(parts))
	}
	return chunks, nil
}

func (s *Stream) ensureResponsesCall(key string) *contract.ToolCallBuffer {
	call := s.responses.calls[key]
	if call == nil {
		call = &contract.ToolCallBuffer{}
		s.responses.calls[key] = call
	}
	return call
}

func (s *Stream) finishResponsesCall(key string, item gjson.Result) (*types.GeminiFunctionCall, error) {
	stored := s.ensureResponsesCall(key)
	delete(s.responses.calls, key)
	s.responses.emittedCalls[key] = true
	return responsesItemToFunctionCall(item, stored)
}

func responsesCallKey(item, root gjson.Result) string {
	for _, value := range []string{
		item.Get("call_id").String(),
		item.Get("id").String(),
		root.Get("item_id").String(),
		root.Get("call_id").String(),
	} {
		if value != "" {
			return value
		}
	}
	return fmt.Sprintf("idx_%d", root.Get("output_index").Int())
}
