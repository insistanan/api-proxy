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
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/agentpaths"
)

const maxSourceBytes = 64 << 20
const maxCacheBytes = 4 << 20
const maxCacheEntries = 2
const cacheIdleTTL = 5 * time.Minute

type openCodeDBCache struct {
	path  string
	stamp string
}

type codexTitleCache struct {
	path   string
	stamp  string
	titles map[string]string
}

type Service struct {
	mu           sync.Mutex
	scanMu       sync.Mutex
	loadGate     chan struct{}
	sessions     map[string]Session
	cache        []*transcript
	cacheTimer   *time.Timer
	readFailures map[string]readFailure
	snapshots    map[string]Listing
	scannedAt    map[string]time.Time
	openCodeDB   openCodeDBCache
	codexTitles  codexTitleCache
	deletes      map[string]*deletePlan
	undo         map[string]*deleteReceipt
}

func New() *Service {
	return &Service{
		sessions:  map[string]Session{},
		snapshots: map[string]Listing{}, scannedAt: map[string]time.Time{},
		deletes: map[string]*deletePlan{}, undo: map[string]*deleteReceipt{},
		loadGate:     make(chan struct{}, 1),
		readFailures: make(map[string]readFailure),
	}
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
	return s.listLocked(ctx, agent)
}

func (s *Service) listLocked(ctx context.Context, agent string) (Listing, error) {
	defer func() {
		if ctx.Err() != nil {
			s.openCodeDB = openCodeDBCache{}
		}
	}()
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
	if err := ctx.Err(); err != nil {
		return result, err
	}
	s.mu.Lock()
	// 每次扫描替换摘要集合，已删除来源不会永久占用缓存。
	for id, item := range s.sessions {
		if agent == "" || item.Agent == agent {
			delete(s.sessions, id)
		}
	}
	for _, item := range result.Sessions {
		s.sessions[item.Key] = item
	}
	s.mu.Unlock()
	if ctx.Err() == nil {
		for _, current := range agents {
			snapshot := Listing{Sessions: []Session{}, Sources: []SourceStatus{}}
			for _, item := range result.Sessions {
				if item.Agent == current {
					snapshot.Sessions = append(snapshot.Sessions, item)
				}
			}
			for _, source := range result.Sources {
				if source.Agent == current {
					snapshot.Sources = append(snapshot.Sources, source)
				}
			}
			s.snapshots[current] = snapshot
			s.scannedAt[current] = time.Now()
		}
	}
	return result, ctx.Err()
}

// Query 只交付当前页；搜索角标基于五类摘要全集，不以已渲染的页面数量充当总数。
func (s *Service) Query(ctx context.Context, agent, query, project string, offset, limit int, refresh bool) (ListPage, error) {
	result := ListPage{
		Sessions: []Session{}, Sources: []SourceStatus{}, Counts: map[string]int{},
		Projects: map[string]int{}, Offset: offset, Limit: limit,
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) > 4096 || offset < 0 || limit < 1 || limit > 200 {
		return result, fmt.Errorf("会话搜索或分页参数无效")
	}
	agents := []string{"claude", "codex", "opencode", "pi", "dsh"}
	if agent != "" {
		valid := false
		for _, candidate := range agents {
			if candidate == agent {
				valid = true
			}
		}
		if !valid {
			return result, fmt.Errorf("未知客户端: %s", agent)
		}
		agents = []string{agent}
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	items := []Session{}
	for _, current := range agents {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.Counts[current] = 0
		if refresh || time.Since(s.scannedAt[current]) > 30*time.Second {
			if _, err := s.listLocked(ctx, current); err != nil {
				return result, err
			}
		}
		snapshot := s.snapshots[current]
		result.Sources = append(result.Sources, snapshot.Sources...)
		for _, item := range snapshot.Sessions {
			if query != "" && !strings.Contains(strings.ToLower(item.Title+"\n"+item.Project+"\n"+item.Summary+"\n"+item.ID), query) {
				continue
			}
			result.Counts[current]++
			result.Projects[item.Project]++
			if project != "" && item.Project != project {
				continue
			}
			items = append(items, item)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Updated == items[j].Updated {
			return items[i].Key < items[j].Key
		}
		return items[i].Updated > items[j].Updated
	})
	result.Total = len(items)
	if offset < len(items) {
		result.Sessions = items[offset : offset+min(limit, len(items)-offset)]
	}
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
		configured, piErr := piSessionRoot(root)
		if piErr != nil {
			status.addError(piErr.Error())
			return nil, []SourceStatus{status}
		}
		if configured != "" {
			roots = []string{configured}
		}
	}
	items := []Session{}
	statuses := []SourceStatus{}
	for _, sessionRoot := range roots {
		found, state := s.scanSessionRoot(ctx, agent, sessionRoot)
		items = append(items, found...)
		statuses = append(statuses, state)
	}
	if agent == "codex" {
		if indexStatus := s.applyCodexTitles(ctx, root, items); indexStatus != nil {
			statuses = append(statuses, *indexStatus)
		}
	}
	return items, statuses
}

// piSessionRoot 解析 pi 的会话目录；返回空串表示沿用默认 sessions 目录。
func piSessionRoot(root string) (string, error) {
	configured := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR"))
	if configured == "" {
		raw, readErr := os.ReadFile(filepath.Join(root, "settings.json"))
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return "", readErr
		}
		if readErr == nil {
			if !gjson.ValidBytes(raw) {
				return "", errors.New("pi settings.json 不是有效 JSON")
			}
			configured = gjson.GetBytes(raw, "sessionDir").String()
		}
	}
	if configured == "" {
		return "", nil
	}
	if strings.HasPrefix(configured, "~/") || strings.HasPrefix(configured, "~\\") {
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return "", homeErr
		}
		configured = filepath.Join(home, configured[2:])
	}
	if !filepath.IsAbs(configured) {
		return "", errors.New("相对 sessionDir 需要原始启动目录，无法全局枚举: " + configured)
	}
	return configured, nil
}

// scanSessionRoot 扫描单个会话根目录：遍历文件、按 agent 去重，再有界并发读取摘要。
func (s *Service) scanSessionRoot(ctx context.Context, agent, sessionRoot string) ([]Session, SourceStatus) {
	state := SourceStatus{Agent: agent, Path: sessionRoot, Errors: []string{}}
	info, statErr := os.Stat(sessionRoot)
	if errors.Is(statErr, os.ErrNotExist) {
		return nil, state
	}
	if statErr != nil {
		state.addError(statErr.Error())
		return nil, state
	}
	if !info.IsDir() {
		state.addError("会话来源必须是目录")
		return nil, state
	}
	state.Exists = true
	type scannedFile struct {
		path string
		info fs.FileInfo
	}
	files := []scannedFile{}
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
			if entry.Name() == ".api-proxy-trash" {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		if agent == "claude" && strings.HasPrefix(name, "agent-") {
			return nil
		}
		if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst") || strings.HasSuffix(name, ".jsonl.zstd") {
			fileInfo, infoErr := entry.Info()
			if infoErr != nil {
				state.addError(path + ": " + infoErr.Error())
				return nil
			}
			files = append(files, scannedFile{path: path, info: fileInfo})
		}
		if len(files) > 50000 {
			return fmt.Errorf("会话文件超过 50000，扫描未完成，请缩小数据目录")
		}
		return nil
	})
	if walkErr != nil {
		state.addError(walkErr.Error())
	}
	infoByPath := make(map[string]fs.FileInfo, len(files))
	paths := make([]string, len(files))
	for i, file := range files {
		paths[i] = file.path
		if file.info != nil {
			infoByPath[file.path] = file.info
		}
	}
	paths = latestSessionFiles(agent, paths)
	// 有界并发读取摘要，避免大量 JSONL 在冷缓存下逐个等待磁盘。
	type summaryResult struct {
		item Session
		err  error
		path string
	}
	results := make([]summaryResult, len(paths))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for worker := 0; worker < min(4, len(paths)); worker++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				path := paths[index]
				item, err := s.summaryWithInfo(ctx, agent, sessionRoot, path, infoByPath[path])
				results[index] = summaryResult{item: item, err: err, path: path}
			}
		}()
	}
	for index := range paths {
		if ctx.Err() != nil {
			break
		}
		jobs <- index
	}
	close(jobs)
	workers.Wait()
	items := []Session{}
	for _, result := range results {
		if result.path == "" {
			continue
		}
		if result.err != nil {
			state.addError(result.path + ": " + result.err.Error())
		} else {
			items = append(items, result.item)
		}
	}
	return items, state
}

// latestSessionFiles 对 dsh 只保留每个目录的最新代，对 codex 合并同一 rollout 的压缩副本。
func latestSessionFiles(agent string, files []string) []string {
	switch agent {
	case "dsh":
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
	case "codex":
		// 压缩和未压缩的同一 rollout 只展示一次，优先使用无需解压的文件。
		byBase := map[string]string{}
		for _, path := range files {
			base := strings.TrimSuffix(strings.TrimSuffix(path, ".zstd"), ".zst")
			if byBase[base] == "" || path == base {
				byBase[base] = path
			}
		}
		files = nil
		for _, path := range byBase {
			files = append(files, path)
		}
	}
	return files
}

// applyCodexTitles 用 session_index.jsonl 的 thread_name 覆盖标题；索引读取失败时返回来源状态。
// 文件指纹未变化时复用上次解析的标题表，避免每轮扫描重复解析整份索引。
func (s *Service) applyCodexTitles(ctx context.Context, root string, items []Session) *SourceStatus {
	indexPath := filepath.Join(root, "session_index.jsonl")
	info, statErr := os.Stat(indexPath)
	if errors.Is(statErr, os.ErrNotExist) {
		s.codexTitles = codexTitleCache{}
		return nil
	}
	if statErr != nil {
		return &SourceStatus{Agent: "codex", Path: indexPath, Exists: true, Errors: []string{statErr.Error()}, ErrorCount: 1}
	}
	currentStamp := stamp(info)
	titles := s.codexTitles.titles
	var status *SourceStatus
	if s.codexTitles.path != indexPath || s.codexTitles.stamp != currentStamp || titles == nil {
		titles = map[string]string{}
		indexErr := readJSONL(ctx, indexPath, 16<<20, true, func(record gjson.Result) error {
			id, title := record.Get("id").String(), record.Get("thread_name").String()
			if id != "" && title != "" {
				titles[id] = title
			}
			return nil
		})
		if indexErr != nil && !errors.Is(indexErr, os.ErrNotExist) {
			status = &SourceStatus{Agent: "codex", Path: indexPath, Exists: true, Errors: []string{indexErr.Error()}, ErrorCount: 1}
			s.codexTitles = codexTitleCache{}
		} else {
			s.codexTitles = codexTitleCache{path: indexPath, stamp: currentStamp, titles: titles}
		}
	}
	for index := range items {
		if title := titles[items[index].ID]; title != "" {
			items[index].Title = title
		}
	}
	return status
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
	return s.summaryWithInfo(ctx, agent, root, path, nil)
}

func (s *Service) summaryWithInfo(ctx context.Context, agent, root, path string, info fs.FileInfo) (Session, error) {
	if info == nil {
		var err error
		info, err = os.Stat(path)
		if err != nil {
			return Session{}, err
		}
	}
	cacheKey := key(agent, path, "")
	if agent == "dsh" {
		cacheKey = key(agent, filepath.Dir(path), "")
	}
	s.mu.Lock()
	cached, exists := s.sessions[cacheKey]
	s.mu.Unlock()
	if exists && cached.Source == path && cached.fingerprint == stamp(info) {
		// 索引标题在扫描末尾覆盖；缓存仍保留文件标题，使索引删除或改名立即生效。
		if agent == "codex" {
			cached.Title = cached.sourceTitle
		}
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
		item.Subagent = item.Subagent || record.Get("isSidechain").Bool() || record.Get("payload.source.subagent").Exists()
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
	readErr := readJSONL(ctx, path, 128<<10, false, visit)
	if readErr != nil {
		return Session{}, readErr
	}
	if info.Size() > 128<<10 && strings.HasSuffix(path, ".jsonl") {
		if err := readJSONLTail(ctx, path, 64<<10, visit); err != nil {
			return Session{}, err
		}
	}
	if item.Title == "" {
		item.Title = item.ID
	}
	if item.ID == "" {
		return Session{}, fmt.Errorf("会话记录缺少 ID")
	}
	item.sourceTitle = item.Title
	switch agent {
	case "claude":
		item.Resume = "claude --resume " + quote(item.ID)
	case "codex":
		item.Resume = "codex resume " + quote(item.ID)
	case "pi":
		item.Resume = "pi --session " + quote(path)
	case "dsh":
		item.ResumeReason = "DSH 的恢复参数由启动 profile 决定，历史记录未提供所属 profile。请在原生 DSH 选择此会话，或复制会话 ID 使用已安装 profile 的恢复入口。"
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
		line, readErr := readBoundedLine(buffered)
		consumed += int64(len(line))
		lineNumber++
		if consumed > limit {
			if complete {
				if limit == maxSourceBytes {
					return ErrSessionTooLarge
				}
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
	loaded := &transcript{session: item, revision: revision, messages: messages, turns: []Turn{}, notices: notices}
	for index, message := range messages {
		loaded.bytes += 256 + len(message.ID) + len(message.Model)
		text := messageText(message)
		if message.Role == "user" {
			loaded.turns = append(loaded.turns, Turn{Index: index, Title: short(text, 100)})
		}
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
