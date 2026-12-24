package history

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/clients/agentpaths"
)

func (s *Service) load(ctx context.Context, id string) (*transcript, error) {
	return s.loadRevision(ctx, id, "", false)
}

func (s *Service) loadRevision(ctx context.Context, id, previous string, background bool) (*transcript, error) {
	// 详情整解析有硬上限，并串行限流，避免并发请求放大解压与正文内存。
	select {
	case s.loadGate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.loadGate }()
	s.mu.Lock()
	item, exists := s.sessions[id]
	s.mu.Unlock()
	if !exists {
		return nil, fmt.Errorf("会话未找到，请刷新列表")
	}
	if item.Agent == "dsh" {
		entries, err := os.ReadDir(filepath.Dir(item.Source))
		if err != nil {
			return nil, err
		}
		previousSource := item.Source
		for _, entry := range entries {
			if !entry.IsDir() && generation(entry.Name()) > generation(item.Source) {
				item.Source = filepath.Join(filepath.Dir(item.Source), entry.Name())
			}
		}
		if item.Source != previousSource {
			item.fingerprint = ""
			s.mu.Lock()
			s.sessions[id] = item
			s.mu.Unlock()
		}
	}
	if err := agentpaths.Within(item.root, item.Source); err != nil {
		return nil, err
	}
	info, err := os.Stat(item.Source)
	if err != nil {
		return nil, err
	}
	// OpenCode 数据库由多个会话共享，不能按整个数据库的大小跳过。
	if background && item.schema == "" && info.Size() > maxSourceBytes {
		return nil, ErrSessionTooLarge
	}
	revision := item.Source + ":" + stamp(info)
	if item.schema != "" {
		revision += sqliteSidecarStamp(item.Source)
	}
	if previous != "" && item.schema != "legacy" && previous == revision {
		return nil, nil
	}
	// 同一坏文件不必每轮全量解压；人工阅读仍允许立即重试。
	if failed, ok := s.readFailures[id]; background && ok && failed.revision == revision && time.Now().Before(failed.until) && item.schema != "legacy" {
		return nil, failed.err
	}
	s.mu.Lock()
	now := time.Now()
	s.evictExpiredCacheLocked(now)
	for _, cached := range s.cache {
		if item.schema != "legacy" && cached.session.Key == id && cached.revision == revision {
			cached.lastAccess = now
			s.rescheduleCacheTimerLocked()
			s.mu.Unlock()
			return cached, nil
		}
	}
	s.mu.Unlock()
	var messages []Message
	var notices []string
	if item.schema != "" {
		messages, err = readOpenCode(ctx, item)
	} else if background {
		messages, notices, err = readMessagesWithLimit(ctx, item, maxSourceBytes)
	} else {
		messages, notices, err = readMessages(ctx, item)
	}
	if err != nil {
		if background && ctx.Err() == nil && item.schema != "legacy" {
			if len(s.readFailures) >= 1024 {
				clear(s.readFailures)
			}
			s.readFailures[id] = readFailure{revision: revision, until: time.Now().Add(10 * time.Minute), err: err}
		}
		return nil, err
	}
	delete(s.readFailures, id)
	after, err := os.Stat(item.Source)
	if err != nil {
		return nil, err
	}
	afterRevision := item.Source + ":" + stamp(after)
	if item.schema != "" {
		afterRevision += sqliteSidecarStamp(item.Source)
	}
	if afterRevision != revision {
		return nil, ErrSessionChanged
	}
	if item.schema == "legacy" {
		// 旧版消息与内容块分散存储，不能只用 session.json 的时间戳缓存。
		hash := sha256.New()
		if err := json.NewEncoder(hash).Encode(messages); err != nil {
			return nil, err
		}
		revision = fmt.Sprintf("%x", hash.Sum(nil))
	}
	if previous != "" && previous == revision {
		return nil, nil
	}
	loaded := &transcript{session: item, revision: revision, messages: messages, notices: notices}
	loaded.turns = buildTurns(messages)
	for _, message := range messages {
		loaded.bytes += 256 + len(message.ID) + len(message.Model)
		for _, block := range message.Blocks {
			loaded.bytes += 128 + len(block.Text) + len(block.Name) + len(block.CallID)
		}
	}
	if loaded.bytes <= maxCacheBytes {
		s.mu.Lock()
		now := time.Now()
		loaded.lastAccess = now
		s.evictExpiredCacheLocked(now)
		kept := []*transcript{loaded}
		size := loaded.bytes
		for _, cached := range s.cache {
			if cached.session.Key != id && size+cached.bytes <= maxCacheBytes && len(kept) < maxCacheEntries {
				kept = append(kept, cached)
				size += cached.bytes
			}
		}
		s.cache = kept
		s.rescheduleCacheTimerLocked()
		s.mu.Unlock()
	}
	return loaded, nil
}

func buildTurns(messages []Message) []Turn {
	turns := []Turn{}
	for index, message := range messages {
		if message.Role != "user" {
			continue
		}
		if title := turnTitle(message); title != "" {
			turns = append(turns, Turn{Index: index, Title: title, Time: message.Time})
		}
	}
	return turns
}

func turnTitle(message Message) string {
	var texts []string
	images := 0
	for _, block := range message.Blocks {
		switch block.Kind {
		case "text":
			if text := strings.TrimSpace(block.Text); text != "" && !injected(text) {
				texts = append(texts, text)
			}
		case "image":
			images++
		}
	}
	switch {
	case len(texts) > 0:
		return short(strings.Join(texts, " "), 100)
	case images > 1:
		return fmt.Sprintf("[图片 ×%d]", images)
	case images == 1:
		return "[图片]"
	default:
		return ""
	}
}

func (s *Service) evictExpiredCacheLocked(now time.Time) {
	if len(s.cache) == 0 {
		s.stopCacheTimerLocked()
		return
	}
	cutoff := now.Add(-cacheIdleTTL)
	kept := s.cache[:0]
	for _, cached := range s.cache {
		if cached.lastAccess.After(cutoff) {
			kept = append(kept, cached)
		}
	}
	if len(kept) == 0 {
		s.cache = nil
	} else {
		s.cache = kept
	}
	s.rescheduleCacheTimerLocked()
}

func (s *Service) stopCacheTimerLocked() {
	if s.cacheTimer != nil {
		s.cacheTimer.Stop()
		s.cacheTimer = nil
	}
}

func (s *Service) rescheduleCacheTimerLocked() {
	if len(s.cache) == 0 {
		s.stopCacheTimerLocked()
		return
	}
	earliest := s.cache[0].lastAccess
	for _, cached := range s.cache[1:] {
		if cached.lastAccess.Before(earliest) {
			earliest = cached.lastAccess
		}
	}
	wait := time.Until(earliest.Add(cacheIdleTTL))
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	s.stopCacheTimerLocked()
	s.cacheTimer = time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.evictExpiredCacheLocked(time.Now())
	})
}

func (s *Service) Page(ctx context.Context, id, expected string, offset, limit int) (Page, error) {
	loaded, err := s.load(ctx, id)
	if err != nil {
		return Page{}, err
	}
	if expected != "" && expected != loaded.revision {
		return Page{}, fmt.Errorf("会话已更新，请刷新后继续读取")
	}
	if offset < 0 {
		offset = max(0, len(loaded.messages)-limit)
	}
	if offset > len(loaded.messages) {
		return Page{}, fmt.Errorf("消息位置已失效，请刷新")
	}
	end := min(offset+limit, len(loaded.messages))
	messages := make([]Message, 0, end-offset)
	for _, original := range loaded.messages[offset:end] {
		message := original
		message.Blocks = append([]Block{}, original.Blocks...)
		for index := range message.Blocks {
			block := &message.Blocks[index]
			if block.Kind == "image" {
				block.Text = ""
				block.More = true
				continue
			}
			runes := []rune(block.Text)
			if len(runes) > 4000 {
				block.Text = string(runes[:4000])
				block.More = true
			}
		}
		messages = append(messages, message)
	}
	return Page{Session: loaded.session, Revision: loaded.revision, Messages: messages, Turns: loaded.turns, Offset: offset, Total: len(loaded.messages), Notices: loaded.notices}, nil
}

func (s *Service) Content(ctx context.Context, id, revision string, message, block, offset, limit int) (string, int, error) {
	loaded, err := s.load(ctx, id)
	if err != nil {
		return "", 0, err
	}
	if revision == "" || loaded.revision != revision {
		return "", 0, fmt.Errorf("会话版本已变化，请刷新")
	}
	if message < 0 || message >= len(loaded.messages) || block < 0 || block >= len(loaded.messages[message].Blocks) {
		return "", 0, fmt.Errorf("内容位置无效")
	}
	text := []rune(loaded.messages[message].Blocks[block].Text)
	if offset < 0 || offset > len(text) {
		return "", 0, fmt.Errorf("内容偏移无效")
	}
	return string(text[offset:min(offset+limit, len(text))]), len(text), nil
}

type SearchMatch struct {
	Index  int    `json:"index"`
	Title  string `json:"title"`
	Block  int    `json:"block"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

func (s *Service) Search(ctx context.Context, id, query string) ([]SearchMatch, bool, string, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" || len(query) > 4096 {
		return nil, false, "", fmt.Errorf("搜索内容不能为空且不能超过 4096 字节")
	}
	loaded, err := s.load(ctx, id)
	if err != nil {
		return nil, false, "", err
	}
	matches := []SearchMatch{}
	needleLength := utf8.RuneCountInString(query)
	for index, message := range loaded.messages {
		if err := ctx.Err(); err != nil {
			return nil, false, "", err
		}
		for blockIndex, block := range message.Blocks {
			if block.Kind == "image" {
				continue
			}
			text := strings.ToLower(block.Text)
			var original []rune
			for byteOffset, runeOffset := 0, 0; byteOffset < len(text); {
				found := strings.Index(text[byteOffset:], query)
				if found < 0 {
					break
				}
				position := runeOffset + utf8.RuneCountInString(text[byteOffset:byteOffset+found])
				if len(matches) >= 200 {
					return matches, true, loaded.revision, nil
				}
				if original == nil {
					original = []rune(block.Text)
				}
				matches = append(matches, SearchMatch{
					Index: index, Block: blockIndex, Offset: position, Length: needleLength,
					Title: short(string(original[max(0, position-30):min(len(original), position+needleLength+70)]), 100),
				})
				byteOffset += found + len(query)
				runeOffset = position + needleLength
			}
		}
	}
	return matches, false, loaded.revision, nil
}
