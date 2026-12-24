package history

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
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
}

func New() *Service {
	return &Service{
		sessions:  map[string]Session{},
		snapshots: map[string]Listing{}, scannedAt: map[string]time.Time{},
		deletes:      map[string]*deletePlan{},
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

func selectedAgents(agent string) ([]string, error) {
	agents := []string{"claude", "codex", "opencode", "pi", "dsh"}
	if agent == "" {
		return agents, nil
	}
	if !slices.Contains(agents, agent) {
		return nil, fmt.Errorf("未知客户端: %s", agent)
	}
	return []string{agent}, nil
}

func sortSessions(items []Session) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Updated == items[j].Updated {
			return items[i].Key < items[j].Key
		}
		return items[i].Updated > items[j].Updated
	})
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
	agents, err := selectedAgents(agent)
	if err != nil {
		return result, err
	}
	snapshots := make(map[string]Listing, len(agents))
	for _, current := range agents {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		items, sources := s.scan(ctx, current)
		sortSessions(items)
		snapshots[current] = Listing{Sessions: append([]Session{}, items...), Sources: append([]SourceStatus{}, sources...)}
		result.Sessions = append(result.Sessions, items...)
		result.Sources = append(result.Sources, sources...)
	}
	if len(agents) > 1 {
		sortSessions(result.Sessions)
	}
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
			s.snapshots[current] = snapshots[current]
			s.scannedAt[current] = time.Now()
		}
	}
	return result, ctx.Err()
}

// Resolve 只从该客户端的扫描结果精确定位，不把工作区或接管命令当作可读取的路径。
func (s *Service) Resolve(ctx context.Context, agent, id, workspace string) (Session, error) {
	if agent == "" || id == "" || !filepath.IsAbs(workspace) {
		return Session{}, fmt.Errorf("缺少客户端、会话编号或工作区")
	}
	listing, err := s.List(ctx, agent)
	if err != nil {
		return Session{}, err
	}
	return matchSession(listing.Sessions, agent, id, filepath.Clean(workspace))
}

func matchSession(items []Session, agent, id, workspace string) (Session, error) {
	var found Session
	for _, item := range items {
		if item.Agent != agent || item.ID != id {
			continue
		}
		project := filepath.Clean(item.Project)
		if project != workspace && (runtime.GOOS != "windows" || !strings.EqualFold(project, workspace)) {
			continue
		}
		if found.Key != "" {
			return Session{}, fmt.Errorf("存在多个匹配的本机会话，请在对话页核对来源")
		}
		found = item
	}
	if found.Key == "" {
		return Session{}, fmt.Errorf("尚未找到匹配的本机会话，请确认记录已保存且工作区一致")
	}
	return found, nil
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
	agents, err := selectedAgents(agent)
	if err != nil {
		return result, err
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
	sortSessions(items)
	result.Total = len(items)
	if offset < len(items) {
		result.Sessions = items[offset : offset+min(limit, len(items)-offset)]
	}
	return result, ctx.Err()
}

// 恢复命令只复制给用户，不在服务端执行；单引号兼容 PowerShell 与 POSIX shell。
func quote(value string) string {
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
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
