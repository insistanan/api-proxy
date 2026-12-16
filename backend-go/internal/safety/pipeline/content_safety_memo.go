package pipeline

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"sync"
	"time"
	"unsafe"

	"insistanan/api-proxy/internal/safety/sensitive"
)

var sha256HashPool = sync.Pool{
	New: func() any { return sha256.New() },
}

// sha256String 零拷贝计算字符串 SHA-256，避免将大段正文转换为 []byte 产生堆拷贝。
func sha256String(text string) [sha256.Size]byte {
	h := sha256HashPool.Get().(hash.Hash)
	h.Reset()
	_, _ = h.Write(unsafe.Slice(unsafe.StringData(text), len(text)))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	sha256HashPool.Put(h)
	return sum
}

const (
	// safetyMemoMinBytes 下调至 48 字节以覆盖常见短消息与工具参数，避免短字段每轮重复扫描。
	safetyMemoMinBytes = 48
	// safetyMemoMaxEntries 扩容至两代 32K 条（仅存 32B 摘要与偏移，不存原文），
	// 防止长上下文多轮对话与多会话并发时频繁换代失效。
	safetyMemoMaxEntries = 32768
	safetyMemoMaxHits    = 131072
)

// 缓存只保存摘要、规则名和区间，不持有历史正文或原值。
// 生命周期绑定不可变配置快照；两代容量同时受条目数与命中数约束。
type safetyDetectionMemo struct {
	mu       sync.Mutex
	current  map[[32]byte][]sensitive.RedactionMatch
	previous map[[32]byte][]sensitive.RedactionMatch
	hits     int
}

// knownCleanMemo 缓存特定会话只读映射快照下"已知原值复查无命中且占位符校验通过"的
// 历史文本摘要（借鉴 magpie sentMemo 思想）。仅在 Vault 只读共享未变更的会话快照
// （snapshotID != 0）时使用；一旦本轮新识别出任意敏感值，snapshotID 归零自动旁路。
type knownCleanMemo struct {
	mu       sync.Mutex
	current  map[[32]byte]struct{}
	previous map[[32]byte]struct{}
}

func knownCleanKey(snapshotID uint64, sum [sha256.Size]byte) [sha256.Size]byte {
	var buf [8 + sha256.Size]byte
	binary.LittleEndian.PutUint64(buf[:8], snapshotID)
	copy(buf[8:], sum[:])
	return sha256.Sum256(buf[:])
}

func (m *knownCleanMemo) isClean(snapshotID uint64, text string, digest *segmentDigest) bool {
	if snapshotID == 0 || len(text) < safetyMemoMinBytes {
		return false
	}
	key := knownCleanKey(snapshotID, digest.hash(text))
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.current[key]; ok {
		return true
	}
	if _, ok := m.previous[key]; ok {
		m.storeLocked(key)
		return true
	}
	return false
}

func (m *knownCleanMemo) markClean(snapshotID uint64, text string, digest *segmentDigest) {
	if snapshotID == 0 || len(text) < safetyMemoMinBytes {
		return
	}
	key := knownCleanKey(snapshotID, digest.hash(text))
	m.mu.Lock()
	m.storeLocked(key)
	m.mu.Unlock()
}

func (m *knownCleanMemo) storeLocked(key [32]byte) {
	if _, exists := m.current[key]; exists {
		return
	}
	if m.current == nil || len(m.current) >= safetyMemoMaxEntries {
		m.previous = m.current
		m.current = make(map[[32]byte]struct{})
	}
	m.current[key] = struct{}{}
}

type segmentDigest struct {
	sum   [sha256.Size]byte
	ready bool
}

func (d *segmentDigest) hash(text string) [sha256.Size]byte {
	if !d.ready {
		d.sum = sha256String(text)
		d.ready = true
	}
	return d.sum
}

func memoCacheKey(kind byte, version int64, sum [sha256.Size]byte, field string) [sha256.Size]byte {
	const headerLen = 1 + 8 + sha256.Size // 41
	var stack [128]byte
	if headerLen+len(field) <= len(stack) {
		stack[0] = kind
		binary.LittleEndian.PutUint64(stack[1:9], uint64(version))
		copy(stack[9:41], sum[:])
		n := headerLen + copy(stack[headerLen:], field)
		return sha256.Sum256(stack[:n])
	}
	h := sha256HashPool.Get().(hash.Hash)
	h.Reset()
	stack[0] = kind
	binary.LittleEndian.PutUint64(stack[1:9], uint64(version))
	copy(stack[9:41], sum[:])
	_, _ = h.Write(stack[:headerLen])
	_, _ = h.Write(unsafe.Slice(unsafe.StringData(field), len(field)))
	var key [sha256.Size]byte
	h.Sum(key[:0])
	sha256HashPool.Put(h)
	return key
}

func (m *safetyDetectionMemo) find(kind byte, field, text string, version int64, digest *segmentDigest, detect func() []sensitive.RedactionMatch) []sensitive.RedactionMatch {
	if len(text) < safetyMemoMinBytes {
		return detect()
	}
	sum := digest.hash(text)
	key := memoCacheKey(kind, version, sum, field)
	m.mu.Lock()
	stored, ok := m.current[key]
	if !ok {
		stored, ok = m.previous[key]
		if ok {
			m.storeLocked(key, stored)
		}
	}
	m.mu.Unlock()
	if ok {
		if len(stored) == 0 {
			return nil
		}
		matches := append([]sensitive.RedactionMatch(nil), stored...)
		for i := range matches {
			matches[i].Original = text[matches[i].Start:matches[i].End]
		}
		return matches
	}
	matches := detect()
	if len(matches) > 512 {
		return matches
	}
	if len(matches) > 0 {
		stored = append([]sensitive.RedactionMatch(nil), matches...)
		for i := range stored {
			stored[i].Original = ""
		}
	} else {
		stored = nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.storeLocked(key, stored)
	return matches
}

func (m *safetyDetectionMemo) storeLocked(key [32]byte, stored []sensitive.RedactionMatch) {
	if _, exists := m.current[key]; exists {
		return
	}
	if m.current == nil || len(m.current) >= safetyMemoMaxEntries || m.hits+len(stored) > safetyMemoMaxHits {
		m.previous = m.current
		m.current = make(map[[32]byte][]sensitive.RedactionMatch)
		m.hits = 0
	}
	if _, exists := m.current[key]; !exists {
		m.current[key] = stored
		m.hits += len(stored)
	}
}

func (s *contentSafetySnapshot) credentialMatches(field, text string, digest *segmentDigest) []sensitive.RedactionMatch {
	if !s.settings.Credential.Enabled {
		return nil
	}
	return s.memo.find('c', field, text, 0, digest, func() []sensitive.RedactionMatch {
		return s.credential.FindField(field, text)
	})
}

func (s *contentSafetySnapshot) infoMatches(field, text string, digest *segmentDigest) []sensitive.RedactionMatch {
	if !s.settings.SensitiveInfo.Enabled {
		return nil
	}
	// 身份证规则拒绝未来出生日期，跨 UTC 日期后必须重新检测。
	return s.memo.find('i', field, text, time.Now().UTC().Unix()/86400, digest, func() []sensitive.RedactionMatch {
		return s.info.FindField(field, text)
	})
}

func (s *contentSafetySnapshot) customMatches(text string, digest *segmentDigest) []sensitive.RedactionMatch {
	return s.memo.find('r', "", text, 0, digest, func() []sensitive.RedactionMatch {
		return s.custom.FindAll(text)
	})
}
