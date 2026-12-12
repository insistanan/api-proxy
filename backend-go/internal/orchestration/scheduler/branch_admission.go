package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"
)

const (
	// BranchQueueTimeout 是新分支等待名额的上限。
	BranchQueueTimeout = 3 * time.Minute
	// knownBranchWindow 内再次到达的已识别分支视为进行中的任务。
	// 工具执行期间分支没有在途请求，但拦下它的后续请求会浪费之前已消耗的上下文。
	knownBranchWindow = 30 * time.Minute
)

var (
	ErrBranchCapacity     = errors.New("渠道分支并发额度已满")
	ErrBranchQueueTimeout = fmt.Errorf("%w，排队等待超过 3 分钟", ErrBranchCapacity)
)

type branchWaiter struct {
	activity channelConversation
	ready    chan struct{}
	// release 在移交名额时于锁内写入，等待方从 ready 或锁之后读取。
	release func()
}

type branchQueue struct {
	limit   int
	waiters []*branchWaiter
	known   map[channelConversation]time.Time
}

// AdmitChannelConversation 只限制新分支：在途或近期发过请求的已识别分支直接放行，可能暂时超过上限。
// 新分支满额时按 FIFO 排队（队列长度同上限），释放名额后立即移交给队首；队列已满才返回 ErrBranchCapacity。
func (s *ChannelScheduler) AdmitChannelConversation(ctx context.Context, kind ChannelKind, channelID, conversationID, branchKey string, limit int) (func(), error) {
	if limit < 1 {
		return nil, fmt.Errorf("渠道分支并发上限必须是正整数")
	}
	if s == nil || channelID == "" || conversationID == "" {
		return func() {}, nil
	}
	key := channelIdentity{kind: kind, id: channelID}
	now := time.Now()
	s.mu.Lock()
	activity := s.newActivityLocked(conversationID, branchKey)
	queue := s.branchQueueLocked(key)
	// 上限调高后立即放行已在排队的请求。
	queue.limit = limit
	s.grantLocked(key, queue, now)
	active := s.activeConversations[key]
	if active[activity] > 0 || queue.isKnown(activity, now) {
		release := s.registerLocked(key, activity, now)
		s.mu.Unlock()
		return release, nil
	}
	queue.pruneKnown(now)
	if len(queue.waiters) == 0 && len(active) < limit {
		release := s.registerLocked(key, activity, now)
		s.mu.Unlock()
		return release, nil
	}
	if len(queue.waiters) >= limit {
		current := len(active)
		s.mu.Unlock()
		return nil, fmt.Errorf("%w（当前 %d，上限 %d，排队已满）", ErrBranchCapacity, current, limit)
	}
	waiter := &branchWaiter{activity: activity, ready: make(chan struct{})}
	queue.waiters = append(queue.waiters, waiter)
	position := len(queue.waiters)
	s.mu.Unlock()
	log.Printf("[Scheduler-BranchQueue] 渠道 %s 分支额度已满（上限 %d），新分支排队第 %d 位", channelID, limit, position)
	return s.waitBranch(ctx, key, waiter)
}

// TrackChannelConversation 登记一次不受上限约束的渠道处理，返回该处理结束时的释放函数。
func (s *ChannelScheduler) TrackChannelConversation(kind ChannelKind, channelID, conversationID, branchKey string) func() {
	if s == nil || channelID == "" || conversationID == "" {
		return func() {}
	}
	key := channelIdentity{kind: kind, id: channelID}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registerLocked(key, s.newActivityLocked(conversationID, branchKey), time.Now())
}

func (s *ChannelScheduler) waitBranch(ctx context.Context, key channelIdentity, waiter *branchWaiter) (func(), error) {
	timer := time.NewTimer(BranchQueueTimeout)
	defer timer.Stop()
	var err error
	select {
	case <-waiter.ready:
		return waiter.release, nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = ErrBranchQueueTimeout
	}
	s.mu.Lock()
	queue := s.branchQueues[key]
	if index := slices.Index(queue.waiters, waiter); index >= 0 {
		queue.waiters = slices.Delete(queue.waiters, index, index+1)
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	// 名额与超时或取消同时到达：取消时归还名额，超时则照常使用。
	if ctx.Err() != nil {
		waiter.release()
		return nil, err
	}
	return waiter.release, nil
}

func (s *ChannelScheduler) newActivityLocked(conversationID, branchKey string) channelConversation {
	activity := channelConversation{conversationID: conversationID, branchKey: branchKey}
	if branchKey == "" {
		s.unidentifiedSeq++
		activity.unidentifiedSeq = s.unidentifiedSeq
	}
	return activity
}

func (s *ChannelScheduler) branchQueueLocked(key channelIdentity) *branchQueue {
	if s.branchQueues == nil {
		s.branchQueues = make(map[channelIdentity]*branchQueue)
	}
	queue := s.branchQueues[key]
	if queue == nil {
		queue = &branchQueue{known: make(map[channelConversation]time.Time)}
		s.branchQueues[key] = queue
	}
	return queue
}

// registerLocked 登记一个在途处理；每个登记项对应一个分支或一个无标识请求，登记项数量即分支占用数。
func (s *ChannelScheduler) registerLocked(key channelIdentity, activity channelConversation, now time.Time) func() {
	if s.activeConversations == nil {
		s.activeConversations = make(map[channelIdentity]map[channelConversation]int)
	}
	active := s.activeConversations[key]
	if active == nil {
		active = make(map[channelConversation]int)
		s.activeConversations[key] = active
	}
	active[activity]++
	if activity.unidentifiedSeq == 0 {
		s.branchQueueLocked(key).known[activity] = now
	}
	return sync.OnceFunc(func() { s.releaseConversation(key, activity) })
}

func (s *ChannelScheduler) releaseConversation(key channelIdentity, activity channelConversation) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.activeConversations[key]
	if active[activity] > 1 {
		active[activity]--
	} else {
		delete(active, activity)
	}
	if len(active) == 0 {
		delete(s.activeConversations, key)
	}
	queue := s.branchQueues[key]
	if queue == nil {
		return
	}
	if activity.unidentifiedSeq == 0 {
		queue.known[activity] = now
	}
	s.grantLocked(key, queue, now)
}

// grantLocked 在同一把锁内把空出的名额直接移交给队首，不唤醒其他等待者，也不留空档给后来者插队。
func (s *ChannelScheduler) grantLocked(key channelIdentity, queue *branchQueue, now time.Time) {
	for len(queue.waiters) > 0 && len(s.activeConversations[key]) < queue.limit {
		waiter := queue.waiters[0]
		queue.waiters[0] = nil
		queue.waiters = queue.waiters[1:]
		waiter.release = s.registerLocked(key, waiter.activity, now)
		close(waiter.ready)
	}
}

func (q *branchQueue) isKnown(activity channelConversation, now time.Time) bool {
	seen, ok := q.known[activity]
	return ok && now.Sub(seen) < knownBranchWindow
}

func (q *branchQueue) pruneKnown(now time.Time) {
	for activity, seen := range q.known {
		if now.Sub(seen) >= knownBranchWindow {
			delete(q.known, activity)
		}
	}
}
