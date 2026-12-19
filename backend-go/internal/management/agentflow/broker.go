package agentflow

import (
	"sync"
)

const subscriberBuffer = 64

type broker struct {
	mu          sync.Mutex
	closed      bool
	runSubs     map[string]map[chan StreamMessage]struct{}
	catalogSubs map[chan StreamMessage]struct{}
}

func newBroker() *broker {
	return &broker{
		runSubs:     make(map[string]map[chan StreamMessage]struct{}),
		catalogSubs: make(map[chan StreamMessage]struct{}),
	}
}

func (b *broker) subscribeRun(runID string) (<-chan StreamMessage, func()) {
	ch := make(chan StreamMessage, subscriberBuffer)
	b.mu.Lock()
	if b.closed {
		close(ch)
		b.mu.Unlock()
		return ch, func() {}
	}
	subs := b.runSubs[runID]
	if subs == nil {
		subs = make(map[chan StreamMessage]struct{})
		b.runSubs[runID] = subs
	}
	subs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if subs := b.runSubs[runID]; subs != nil {
				if _, exists := subs[ch]; exists {
					delete(subs, ch)
					close(ch)
				}
				if len(subs) == 0 {
					delete(b.runSubs, runID)
				}
			}
			b.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (b *broker) subscribeCatalog() (<-chan StreamMessage, func()) {
	ch := make(chan StreamMessage, subscriberBuffer)
	b.mu.Lock()
	if b.closed {
		close(ch)
		b.mu.Unlock()
		return ch, func() {}
	}
	b.catalogSubs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if _, exists := b.catalogSubs[ch]; exists {
				delete(b.catalogSubs, ch)
				close(ch)
			}
			b.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (b *broker) publishRun(runID string, msg StreamMessage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	publish(b.runSubs[runID], msg)
}

func (b *broker) publishCatalog(msg StreamMessage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	publish(b.catalogSubs, msg)
}

// 慢订阅者重新连接后读取事务快照，不能静默丢弃最后一次状态变更。
func publish(subs map[chan StreamMessage]struct{}, msg StreamMessage) {
	for ch := range subs {
		select {
		case ch <- msg:
		default:
			delete(subs, ch)
			close(ch)
		}
	}
}

func (b *broker) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for runID, subs := range b.runSubs {
		for ch := range subs {
			close(ch)
		}
		delete(b.runSubs, runID)
	}
	for ch := range b.catalogSubs {
		close(ch)
		delete(b.catalogSubs, ch)
	}
}
