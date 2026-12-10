package providers

import "insistanan/api-proxy/internal/protocol/sse"

// claudeStreamBlocks shares the downstream block lifecycle; upstream converters
// still decide when to flush text, validate tool calls and end each block.
type claudeStreamBlocks struct {
	next            int
	text, reasoning claudeStreamBlock
}

type claudeStreamBlock struct {
	index  int
	active bool
}

func (s *claudeStreamBlocks) takeIndex() int {
	index := s.next
	s.next++
	return index
}

func (b *claudeStreamBlock) start(out []string, s *claudeStreamBlocks, encode func(int) string) []string {
	if b.active {
		return out
	}
	b.index, b.active = s.takeIndex(), true
	return append(out, encode(b.index))
}

func (b *claudeStreamBlock) stop(out []string) []string {
	if !b.active {
		return out
	}
	b.active = false
	return append(out, sse.ClaudeBlockStop(b.index))
}

func claudeToolEvents(index int, id, name, arguments string) []string {
	return []string{
		sse.ClaudeToolStart(index, id, name),
		sse.ClaudeToolInput(index, arguments),
		sse.ClaudeBlockStop(index),
	}
}
