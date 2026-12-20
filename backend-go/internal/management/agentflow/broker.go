package agentflow

import "sync"

const subscriberBuffer = 64

// 目录订阅不接受详情消息；空键只在目录通道使用。
type broker struct {
	catalog subscriptions[CatalogMessage]
	runs    subscriptions[RunMessage]
}

func newBroker() *broker { return &broker{} }

func (b *broker) close() {
	b.catalog.close()
	b.runs.close()
}

type subscriptions[T any] struct {
	mu     sync.Mutex
	closed bool
	groups map[string]map[chan T]struct{}
}

func (s *subscriptions[T]) subscribe(key string) (<-chan T, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan T, subscriberBuffer)
	if s.closed {
		close(ch)
		return ch, func() {}
	}
	if s.groups == nil {
		s.groups = make(map[string]map[chan T]struct{})
	}
	if s.groups[key] == nil {
		s.groups[key] = make(map[chan T]struct{})
	}
	s.groups[key][ch] = struct{}{}
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if group := s.groups[key]; group != nil {
			if _, ok := group[ch]; ok {
				delete(group, ch)
				close(ch)
			}
			if len(group) == 0 {
				delete(s.groups, key)
			}
		}
	}
}

// 慢订阅者重新连接后读取事务快照，不能静默丢弃最后一次状态变更。
func (s *subscriptions[T]) publish(key string, msg T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	group := s.groups[key]
	for ch := range group {
		select {
		case ch <- msg:
		default:
			delete(group, ch)
			close(ch)
		}
	}
	if len(group) == 0 {
		delete(s.groups, key)
	}
}

func (s *subscriptions[T]) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, group := range s.groups {
		for ch := range group {
			close(ch)
		}
	}
	s.groups = nil
}
