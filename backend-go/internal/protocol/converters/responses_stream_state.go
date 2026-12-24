package converters

import "insistanan/api-proxy/internal/protocol/contract"

// ResponsesStreamState 保存一次 Responses 流式转换的状态；上游协议在流开始时确定。
// 零值可用，不为类型断言保留未检查的 any 通道。
type ResponsesStreamState struct {
	chat   *chatToResponsesState
	stream *responsesStreamState
}

func (s *ResponsesStreamState) chatState() *chatToResponsesState {
	if s.chat == nil {
		s.chat = newChatToResponsesState()
	}
	return s.chat
}

func (s *ResponsesStreamState) ensureResponsesState(model string, original []byte, contexts ...*ResponseToolContext) *responsesStreamState {
	if s.stream == nil {
		s.stream = &responsesStreamState{
			Model: model, Blocks: map[int]*responsesStreamBlock{}, Output: map[int]interface{}{},
			Completion: contract.Completion{Status: "completed"},
		}
	}
	st := s.stream
	if !st.ToolsLoaded {
		st.Tools = responseTools(original, contexts...)
		st.ToolsLoaded = true
	}
	return st
}
