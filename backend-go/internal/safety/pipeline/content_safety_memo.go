package pipeline

import (
	"crypto/sha256"
	"encoding/binary"
	"sync"
	"time"

	"insistanan/api-proxy/internal/safety/sensitive"
)

// 缓存只保存摘要、规则名和区间，不持有历史正文或原值。
// 生命周期绑定不可变配置快照；两代容量同时受条目数与命中数约束。
type safetyDetectionMemo struct {
	mu       sync.Mutex
	current  map[[32]byte][]sensitive.RedactionMatch
	previous map[[32]byte][]sensitive.RedactionMatch
	hits     int
}

type segmentDigest struct {
	sum   [sha256.Size]byte
	ready bool
}

func (d *segmentDigest) hash(text string) [sha256.Size]byte {
	if !d.ready {
		d.sum = sha256.Sum256([]byte(text))
		d.ready = true
	}
	return d.sum
}

func (m *safetyDetectionMemo) find(kind byte, field, text string, version int64, digest *segmentDigest, detect func() []sensitive.RedactionMatch) []sensitive.RedactionMatch {
	if len(text) < 256 {
		return detect()
	}
	sum := digest.hash(text)
	h := sha256.New()
	_, _ = h.Write([]byte{kind})
	var stamp [8]byte
	binary.LittleEndian.PutUint64(stamp[:], uint64(version))
	_, _ = h.Write(stamp[:])
	_, _ = h.Write(sum[:])
	_, _ = h.Write([]byte(field))
	var key [32]byte
	copy(key[:], h.Sum(key[:0]))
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
	stored = append([]sensitive.RedactionMatch(nil), matches...)
	for i := range stored {
		stored[i].Original = ""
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
	if m.current == nil || len(m.current) >= 2048 || m.hits+len(stored) > 8192 {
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
		return redactionMatches(s.credential.FindField(field, text))
	})
}

func (s *contentSafetySnapshot) infoMatches(field, text string, digest *segmentDigest) []sensitive.RedactionMatch {
	if !s.settings.SensitiveInfo.Enabled {
		return nil
	}
	// 身份证规则拒绝未来出生日期，跨 UTC 日期后必须重新检测。
	return s.memo.find('i', field, text, time.Now().UTC().Unix()/86400, digest, func() []sensitive.RedactionMatch {
		return redactionMatches(s.info.FindField(field, text))
	})
}

func (s *contentSafetySnapshot) customMatches(text string, digest *segmentDigest) []sensitive.RedactionMatch {
	return s.memo.find('r', "", text, 0, digest, func() []sensitive.RedactionMatch {
		return redactionMatches(s.custom.FindAll(text))
	})
}
