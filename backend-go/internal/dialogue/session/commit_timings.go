package session

import (
	"math/bits"
	"time"
)

// CommitTimings 汇总采样周期内的提交与流式终态交付耗时，不保存请求或历史。
type CommitTimings struct {
	Commits        uint64
	Encoding       time.Duration
	LockWait       time.Duration
	SQLite         time.Duration
	TerminalWrites uint64
	buckets        [32]uint64
}

func (sm *SessionManager) recordCommitTimings(t *CommitTimings) {
	sm.timingMu.Lock()
	sm.timings.Commits++
	sm.timings.Encoding += t.Encoding
	sm.timings.LockWait += t.LockWait
	sm.timings.SQLite += t.SQLite
	sm.timingMu.Unlock()
}

// ObserveTerminalWrite 只记录已成功刷新的终态。桶上界为 1、2、4 毫秒，依此倍增。
func (sm *SessionManager) ObserveTerminalWrite(elapsed time.Duration) {
	if sm == nil {
		return
	}
	bucket := min(bits.Len64(uint64(max(0, elapsed-1)/time.Millisecond)), len(sm.timings.buckets)-1)
	sm.timingMu.Lock()
	sm.timings.TerminalWrites++
	sm.timings.buckets[bucket]++
	sm.timingMu.Unlock()
}

func (sm *SessionManager) TakeCommitTimings() CommitTimings {
	if sm == nil {
		return CommitTimings{}
	}
	sm.timingMu.Lock()
	defer sm.timingMu.Unlock()
	result := sm.timings
	sm.timings = CommitTimings{}
	return result
}

// TerminalP95 返回所在桶的上界，精度随区间变宽。
func (t CommitTimings) TerminalP95() time.Duration {
	if t.TerminalWrites == 0 {
		return 0
	}
	rank := t.TerminalWrites - t.TerminalWrites/20
	var count uint64
	for i, n := range t.buckets {
		count += n
		if count >= rank {
			return time.Millisecond << i
		}
	}
	return 0
}
