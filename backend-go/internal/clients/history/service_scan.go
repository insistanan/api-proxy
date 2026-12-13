package history

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/agentpaths"
)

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
	paths := []string{}
	infoByPath := map[string]fs.FileInfo{}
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
			paths = append(paths, path)
			infoByPath[path] = fileInfo
		}
		if len(paths) > 50000 {
			return fmt.Errorf("会话文件超过 50000，扫描未完成，请缩小数据目录")
		}
		return nil
	})
	if walkErr != nil {
		state.addError(walkErr.Error())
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
		files = slices.Collect(maps.Values(latest))
	case "codex":
		// 压缩和未压缩的同一 rollout 只展示一次，优先使用无需解压的文件。
		byBase := map[string]string{}
		for _, path := range files {
			base := strings.TrimSuffix(strings.TrimSuffix(path, ".zstd"), ".zst")
			if byBase[base] == "" || path == base {
				byBase[base] = path
			}
		}
		files = slices.Collect(maps.Values(byBase))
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
	if !strings.HasPrefix(filepath.Base(path), "session.v") || (!strings.HasSuffix(path, ".jsonl") && !strings.HasSuffix(path, ".jsonl.zst") && !strings.HasSuffix(path, ".jsonl.zstd")) {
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
