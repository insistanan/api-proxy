package history

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/agentpaths"
)

const maxSourceBytes = 64 << 20
const maxCacheBytes = 16 << 20

type Service struct {
	mu        sync.Mutex
	scanMu    sync.Mutex
	loadGate  chan struct{}
	sessions  map[string]Session
	summaries map[string]Session
	cache     []*transcript
}

func New() *Service {
	return &Service{sessions: map[string]Session{}, summaries: map[string]Session{}, loadGate: make(chan struct{}, 1)}
}

func key(agent, source, id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(agent+"\x00"+source+"\x00"+id)))
}
func stamp(info fs.FileInfo) string {
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}
func short(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

func (s *Service) List(ctx context.Context, agent string) (Listing, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	result := Listing{Sessions: []Session{}, Sources: []SourceStatus{}}
	agents := []string{"claude", "codex", "opencode", "pi", "dsh"}
	if agent != "" {
		found := false
		for _, candidate := range agents {
			if agent == candidate {
				found = true
			}
		}
		if !found {
			return result, fmt.Errorf("未知客户端: %s", agent)
		}
		agents = []string{agent}
	}
	for _, current := range agents {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		items, sources := s.scan(ctx, current)
		result.Sessions = append(result.Sessions, items...)
		result.Sources = append(result.Sources, sources...)
	}
	sort.SliceStable(result.Sessions, func(i, j int) bool {
		if result.Sessions[i].Updated == result.Sessions[j].Updated {
			return result.Sessions[i].Key < result.Sessions[j].Key
		}
		return result.Sessions[i].Updated > result.Sessions[j].Updated
	})
	s.mu.Lock()
	for id, item := range s.sessions {
		if agent == "" || item.Agent == agent {
			delete(s.sessions, id)
		}
	}
	for _, item := range result.Sessions {
		s.sessions[item.Key] = item
	}
	// 每次扫描替换摘要集合，已删除来源不会永久占用缓存。
	for id, item := range s.summaries {
		if agent == "" || item.Agent == agent {
			delete(s.summaries, id)
		}
	}
	for _, item := range result.Sessions {
		s.summaries[item.Key] = item
	}
	s.mu.Unlock()
	return result, ctx.Err()
}

func (s *Service) scan(ctx context.Context, agent string) ([]Session, []SourceStatus) {
	root, err := agentpaths.Root(agent)
	status := SourceStatus{Agent: agent, Path: root, Errors: []string{}}
	if err != nil {
		status.addError(err.Error())
		return nil, []SourceStatus{status}
	}
	if agent == "opencode" {
		return s.scanOpenCode(ctx, root)
	}
	roots := []string{filepath.Join(root, "sessions")}
	switch agent {
	case "claude":
		roots = []string{filepath.Join(root, "projects")}
	case "codex":
		roots = append(roots, filepath.Join(root, "archived_sessions"))
	case "pi":
		configured := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR"))
		if configured == "" {
			raw, readErr := os.ReadFile(filepath.Join(root, "settings.json"))
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				status.addError(readErr.Error())
				return nil, []SourceStatus{status}
			}
			if readErr == nil {
				if !gjson.ValidBytes(raw) {
					status.addError("pi settings.json 不是有效 JSON")
					return nil, []SourceStatus{status}
				}
				configured = gjson.GetBytes(raw, "sessionDir").String()
			}
		}
		if configured != "" {
			if strings.HasPrefix(configured, "~/") || strings.HasPrefix(configured, "~\\") {
				home, homeErr := os.UserHomeDir()
				if homeErr != nil {
					status.addError(homeErr.Error())
					return nil, []SourceStatus{status}
				}
				configured = filepath.Join(home, configured[2:])
			}
			if !filepath.IsAbs(configured) {
				status.addError("相对 sessionDir 需要原始启动目录，无法全局枚举: " + configured)
				return nil, []SourceStatus{status}
			}
			roots = []string{configured}
		}
	}
	items := []Session{}
	statuses := []SourceStatus{}
	for _, sessionRoot := range roots {
		state := SourceStatus{Agent: agent, Path: sessionRoot, Errors: []string{}}
		info, statErr := os.Stat(sessionRoot)
		if errors.Is(statErr, os.ErrNotExist) {
			statuses = append(statuses, state)
			continue
		}
		if statErr != nil {
			state.addError(statErr.Error())
			statuses = append(statuses, state)
			continue
		}
		if !info.IsDir() {
			state.addError("会话来源必须是目录")
			statuses = append(statuses, state)
			continue
		}
		state.Exists = true
		files := []string{}
		walkErr := filepath.WalkDir(sessionRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				state.addError(walkErr.Error())
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if agent == "claude" && strings.HasPrefix(name, "agent-") {
				return nil
			}
			if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst") || strings.HasSuffix(name, ".jsonl.zstd") {
				files = append(files, path)
			}
			if len(files) > 50000 {
				return fmt.Errorf("会话文件超过 50000，扫描未完成，请缩小数据目录")
			}
			return nil
		})
		if walkErr != nil {
			state.addError(walkErr.Error())
		}
		if agent == "dsh" {
			latest := map[string]string{}
			for _, path := range files {
				dir := filepath.Dir(path)
				if generation(path) > generation(latest[dir]) {
					latest[dir] = path
				}
			}
			files = nil
			for _, path := range latest {
				files = append(files, path)
			}
		}
		for _, path := range files {
			if ctx.Err() != nil {
				break
			}
			item, readErr := s.summary(ctx, agent, sessionRoot, path)
			if readErr != nil {
				state.addError(path + ": " + readErr.Error())
				continue
			}
			items = append(items, item)
		}
		statuses = append(statuses, state)
	}
	if agent == "codex" {
		indexPath := filepath.Join(root, "session_index.jsonl")
		titles := map[string]string{}
		indexErr := readJSONL(ctx, indexPath, 16<<20, true, func(record gjson.Result) error {
			id, title := record.Get("id").String(), record.Get("thread_name").String()
			if id != "" && title != "" {
				titles[id] = title
			}
			return nil
		})
		if indexErr != nil && !errors.Is(indexErr, os.ErrNotExist) {
			statuses = append(statuses, SourceStatus{Agent: agent, Path: indexPath, Exists: true, Errors: []string{indexErr.Error()}, ErrorCount: 1})
		}
		for index := range items {
			if title := titles[items[index].ID]; title != "" {
				items[index].Title = title
			}
		}
	}
	return items, statuses
}

func generation(path string) int {
	if !strings.HasPrefix(filepath.Base(path), "session.v") || !(strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.zst") || strings.HasSuffix(path, ".jsonl.zstd")) {
		return -1
	}
	name := strings.TrimPrefix(filepath.Base(path), "session.v")
	value, _, _ := strings.Cut(name, ".")
	number, err := strconv.Atoi(value)
	if err != nil {
		return -1
	}
	return number
}

func (s *Service) summary(ctx context.Context, agent, root, path string) (Session, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Session{}, err
	}
	cacheKey := key(agent, path, "")
	if agent == "dsh" {
		cacheKey = key(agent, filepath.Dir(path), "")
	}
	s.mu.Lock()
	cached, exists := s.summaries[cacheKey]
	s.mu.Unlock()
	if exists && cached.Source == path && cached.fingerprint == stamp(info) {
		return cached, nil
	}
	if err := agentpaths.Within(root, path); err != nil {
		return Session{}, err
	}
	item := Session{Key: cacheKey, Agent: agent, Source: path, root: root, Updated: info.ModTime().UnixMilli(), fingerprint: stamp(info)}
	item.ID = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".zstd"), ".zst"), ".jsonl")
	if agent == "dsh" {
		item.ID = filepath.Base(filepath.Dir(path))
		item.Project = filepath.Base(filepath.Dir(filepath.Dir(path)))
	}
	visit := func(record gjson.Result) error {
		kind := record.Get("type").String()
		if kind == "session_meta" {
			item.ID = first(record, "payload.id", "id")
			item.Project = first(record, "payload.cwd", "cwd")
		}
		if kind == "session" || kind == "header" {
			if id := record.Get("id").String(); id != "" {
				item.ID = id
			}
			item.Project = record.Get("cwd").String()
		}
		if cwd := record.Get("cwd").String(); cwd != "" {
			item.Project = cwd
		}
		if kind == "session_info" {
			if name := record.Get("name").String(); name != "" {
				item.Title = name
			}
		}
		if kind == "custom-title" {
			item.Title = record.Get("customTitle").String()
		}
		for _, message := range parseRecord(agent, record) {
			text := messageText(message)
			if message.Role == "user" && item.Title == "" && !injected(text) {
				item.Title = short(text, 100)
			}
			if text != "" {
				item.Summary = short(text, 180)
			}
		}
		return nil
	}
	readErr := readJSONL(ctx, path, 512<<10, false, visit)
	if readErr != nil {
		return Session{}, readErr
	}
	if info.Size() > 512<<10 && strings.HasSuffix(path, ".jsonl") {
		if err := readJSONLTail(ctx, path, 256<<10, visit); err != nil {
			return Session{}, err
		}
	}
	if item.Title == "" {
		item.Title = item.ID
	}
	if item.ID == "" {
		return Session{}, fmt.Errorf("会话记录缺少 ID")
	}
	switch agent {
	case "claude":
		item.Resume = "claude --resume " + quote(item.ID)
	case "codex":
		item.Resume = "codex resume " + quote(item.ID)
	case "pi":
		item.Resume = "pi --session " + quote(path)
	}
	return item, nil
}

// 恢复命令只复制给用户，不在服务端执行；单引号兼容 PowerShell 与 POSIX shell。
func quote(value string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func readJSONL(ctx context.Context, path string, limit int64, complete bool, visit func(gjson.Result) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var reader io.Reader = file
	if strings.HasSuffix(path, ".zst") || strings.HasSuffix(path, ".zstd") {
		decoder, decodeErr := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
		if decodeErr != nil {
			return fmt.Errorf("解压会话失败: %w", decodeErr)
		}
		defer decoder.Close()
		reader = decoder
	}
	buffered := bufio.NewReaderSize(io.LimitReader(reader, limit+1), 64<<10)
	var consumed int64
	lineNumber := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := buffered.ReadBytes('\n')
		consumed += int64(len(line))
		lineNumber++
		if consumed > limit {
			if complete {
				return fmt.Errorf("会话解压后超过 %d MiB 读取上限", limit>>20)
			}
			return nil
		}
		if len(strings.TrimSpace(string(line))) > 0 {
			if !gjson.ValidBytes(line) {
				if readErr == io.EOF {
					if complete {
						return fmt.Errorf("会话末行尚未写完，请稍后刷新")
					}
					return nil
				}
				return fmt.Errorf("第 %d 行不是有效 JSON", lineNumber)
			}
			if err := visit(gjson.ParseBytes(line)); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("读取会话失败（可能仍在写入压缩帧）: %w", readErr)
		}
	}
}

func (s *Service) load(ctx context.Context, id string) (*transcript, error) {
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
		for _, entry := range entries {
			if !entry.IsDir() && generation(entry.Name()) > generation(item.Source) {
				item.Source = filepath.Join(filepath.Dir(item.Source), entry.Name())
			}
		}
		s.mu.Lock()
		s.sessions[id] = item
		s.mu.Unlock()
	}
	if err := agentpaths.Within(item.root, item.Source); err != nil {
		return nil, err
	}
	info, err := os.Stat(item.Source)
	if err != nil {
		return nil, err
	}
	revision := item.Source + ":" + stamp(info)
	if item.schema != "" {
		revision += sqliteSidecarStamp(item.Source)
	}
	s.mu.Lock()
	for _, cached := range s.cache {
		if item.schema != "legacy" && cached.session.Key == id && cached.revision == revision {
			s.mu.Unlock()
			return cached, nil
		}
	}
	s.mu.Unlock()
	var messages []Message
	var notices []string
	if item.schema != "" {
		messages, err = readOpenCode(ctx, item)
	} else {
		messages, notices, err = readMessages(ctx, item)
	}
	if err != nil {
		return nil, err
	}
	after, err := os.Stat(item.Source)
	if err != nil {
		return nil, err
	}
	afterRevision := item.Source + ":" + stamp(after)
	if item.schema != "" {
		afterRevision += sqliteSidecarStamp(item.Source)
	}
	if afterRevision != revision {
		return nil, fmt.Errorf("会话在读取期间发生变化，请刷新")
	}
	if item.schema == "legacy" {
		// 旧版消息与内容块分散存储，不能只用 session.json 的时间戳缓存。
		hash := sha256.New()
		if err := json.NewEncoder(hash).Encode(messages); err != nil {
			return nil, err
		}
		revision = fmt.Sprintf("%x", hash.Sum(nil))
	}
	loaded := &transcript{session: item, revision: revision, messages: messages, turns: []Turn{}, notices: notices}
	for index, message := range messages {
		loaded.bytes += 256 + len(message.ID) + len(message.Model)
		text := messageText(message)
		if message.Role == "user" && !injected(text) {
			loaded.turns = append(loaded.turns, Turn{Index: index, Title: short(text, 100)})
		}
		for _, block := range message.Blocks {
			loaded.bytes += 128 + len(block.Text) + len(block.Name) + len(block.CallID)
		}
	}
	if loaded.bytes <= maxCacheBytes {
		s.mu.Lock()
		kept := []*transcript{loaded}
		size := loaded.bytes
		for _, cached := range s.cache {
			if cached.session.Key != id && size+cached.bytes <= maxCacheBytes && len(kept) < 4 {
				kept = append(kept, cached)
				size += cached.bytes
			}
		}
		s.cache = kept
		s.mu.Unlock()
	}
	return loaded, nil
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
	Index int    `json:"index"`
	Title string `json:"title"`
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
	for index, message := range loaded.messages {
		if err := ctx.Err(); err != nil {
			return nil, false, "", err
		}
		for _, block := range message.Blocks {
			if block.Kind == "image" {
				continue
			}
			if strings.Contains(strings.ToLower(block.Text), query) {
				if len(matches) >= 200 {
					return matches, true, loaded.revision, nil
				}
				matches = append(matches, SearchMatch{Index: index, Title: short(block.Text, 100)})
				break
			}
		}
	}
	return matches, false, loaded.revision, nil
}

func first(record gjson.Result, paths ...string) string {
	for _, path := range paths {
		if value := record.Get(path); value.Exists() && value.String() != "" {
			return value.String()
		}
	}
	return ""
}
func timestamp(value gjson.Result) int64 {
	if value.Type == gjson.Number {
		number := value.Int()
		if number < 100000000000 {
			number *= 1000
		}
		return number
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String())
	if err != nil {
		return 0
	}
	return parsed.UnixMilli()
}
