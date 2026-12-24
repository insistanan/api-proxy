package history

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/clients/agentpaths"
)

type DeletePreview struct {
	Token   string   `json:"token"`
	Targets []string `json:"targets"`
	Message string   `json:"message"`
}

type DeleteResult struct {
	Message   string `json:"message"`
	Committed bool   `json:"committed"`
}

type deletePlan struct {
	item     Session
	paths    []string
	revision string
	created  time.Time
}

func (s *Service) PreviewDelete(ctx context.Context, id string) (DeletePreview, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	s.mu.Lock()
	item, exists := s.sessions[id]
	s.mu.Unlock()
	if !exists {
		return DeletePreview{}, fmt.Errorf("会话未找到，请刷新列表")
	}
	if err := ctx.Err(); err != nil {
		return DeletePreview{}, err
	}
	paths, err := sessionDeletePaths(ctx, item)
	if err != nil {
		return DeletePreview{}, err
	}
	var revision string
	targets := append([]string{}, paths...)
	if item.Agent == "opencode" && item.schema != "legacy" {
		tables, err := snapshotOpenCode(ctx, item)
		if err != nil {
			return DeletePreview{}, err
		}
		revision, err = snapshotRevision(tables)
		if err != nil {
			return DeletePreview{}, err
		}
		targets = []string{}
		for _, table := range tables {
			targets = append(targets, fmt.Sprintf("%s · %s：%d 条记录", item.Source, table.Name, len(table.Rows)))
		}
	} else {
		revision, err = pathsRevision(ctx, item.root, paths)
		if err != nil {
			return DeletePreview{}, err
		}
	}
	plan := &deletePlan{item: item, paths: paths, revision: revision, created: time.Now()}
	token := uuid.NewString()
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, previous := range s.deletes {
		if time.Since(previous.created) > 5*time.Minute {
			delete(s.deletes, key)
		}
	}
	if len(s.deletes) >= 64 {
		return DeletePreview{}, fmt.Errorf("删除预览过多，请稍后再试")
	}
	s.deletes[token] = plan
	return DeletePreview{
		Token: token, Targets: targets,
		Message: "将永久删除此会话及其专属附件，不清理共享索引、项目或插件配置。请先在原生客户端停止此会话；确认后若记录有变化将拒绝删除。",
	}, nil
}

func sessionDeletePaths(ctx context.Context, item Session) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := agentpaths.Within(item.root, item.Source); err != nil {
		return nil, err
	}
	paths := []string{item.Source}
	add := func(path string) error {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		paths = append(paths, path)
		return nil
	}
	switch item.Agent {
	case "claude", "pi":
		if !strings.HasSuffix(item.Source, ".jsonl") {
			return nil, fmt.Errorf("会话文件类型不受支持")
		}
		if err := add(strings.TrimSuffix(item.Source, ".jsonl")); err != nil {
			return nil, err
		}
	case "codex":
		base := strings.TrimSuffix(strings.TrimSuffix(item.Source, ".zstd"), ".zst")
		paths = nil
		for _, suffix := range []string{"", ".zst", ".zstd"} {
			if err := add(base + suffix); err != nil {
				return nil, err
			}
		}
	case "dsh":
		if generation(item.Source) < 0 || filepath.Base(filepath.Dir(item.Source)) != item.ID {
			return nil, fmt.Errorf("无法确认 DSH 会话目录归属")
		}
		paths = []string{filepath.Dir(item.Source)}
	case "opencode":
		if item.schema != "legacy" {
			return nil, nil
		}
		if item.ID == "" || filepath.Base(item.ID) != item.ID || strings.ContainsAny(item.ID, "/\\") {
			return nil, fmt.Errorf("会话 ID 无效")
		}
		messageDir := filepath.Join(item.root, "message", item.ID)
		entries, err := os.ReadDir(messageDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				return nil, fmt.Errorf("旧版 OpenCode 消息目录存在未知条目")
			}
			path := filepath.Join(messageDir, entry.Name())
			if err := agentpaths.Within(item.root, path); err != nil {
				return nil, err
			}
			raw, err := readBoundedFile(path)
			if err != nil {
				return nil, err
			}
			id := gjson.GetBytes(raw, "id").String()
			if !gjson.ValidBytes(raw) || id == "" || id != strings.TrimSuffix(entry.Name(), ".json") || filepath.Base(id) != id || strings.ContainsAny(id, "/\\") {
				return nil, fmt.Errorf("旧版 OpenCode 消息身份无效")
			}
			if err := add(filepath.Join(item.root, "part", id)); err != nil {
				return nil, err
			}
		}
		if err := add(messageDir); err != nil {
			return nil, err
		}
		if err := add(filepath.Join(item.root, "session_diff", item.ID+".json")); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("不支持删除此来源")
	}
	return paths, nil
}

// 预览签名覆盖专属目录树，拒绝符号链接、根目录本身及确认期间有变化的记录。
func pathsRevision(ctx context.Context, root string, paths []string) (string, error) {
	hash := sha256.New()
	count := 0
	for _, path := range paths {
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("删除目标不能是来源根目录或外部路径")
		}
		if err := agentpaths.Within(root, path); err != nil {
			return "", err
		}
		err = filepath.WalkDir(path, func(current string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				return walkErr
			}
			count++
			if count > 100000 {
				return fmt.Errorf("会话附件超过安全检查上限")
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("会话包含符号链接，拒绝自动删除: %s", current)
			}
			if err := agentpaths.Within(root, current); err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !entry.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("会话包含非普通文件")
			}
			fmt.Fprintf(hash, "%s\x00%s\x00%d\n", current, stamp(info), info.Mode())
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// 调用者持有 scanMu；任何可能生效的变更都使摘要快照和正文缓存失效。
func (s *Service) invalidateHistory(agent string) {
	delete(s.scannedAt, agent)
	delete(s.snapshots, agent)
	if agent == "opencode" {
		s.openCodeDB = openCodeDBCache{}
	}
	if agent == "codex" {
		s.codexTitles = codexTitleCache{}
	}
	s.mu.Lock()
	s.cache = nil
	s.stopCacheTimerLocked()
	s.mu.Unlock()
}

func (s *Service) lockLoadGate(ctx context.Context) error {
	s.scanMu.Lock()
	select {
	case s.loadGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		s.scanMu.Unlock()
		return ctx.Err()
	}
}

func (s *Service) unlockLoadGate() {
	<-s.loadGate
	s.scanMu.Unlock()
}

func (s *Service) Delete(ctx context.Context, id, token string) (DeleteResult, error) {
	if err := s.lockLoadGate(ctx); err != nil {
		return DeleteResult{}, err
	}
	defer s.unlockLoadGate()
	s.mu.Lock()
	plan := s.deletes[token]
	delete(s.deletes, token)
	s.mu.Unlock()
	if plan == nil || plan.item.Key != id || time.Since(plan.created) > 5*time.Minute {
		return DeleteResult{}, fmt.Errorf("删除预览已失效，请重新预览")
	}
	item := plan.item
	result := DeleteResult{}
	defer s.invalidateHistory(item.Agent)
	if item.Agent == "opencode" && item.schema != "legacy" {
		committed, err := deleteOpenCode(ctx, item, plan.revision)
		result.Committed = committed
		if err != nil {
			return result, err
		}
	} else {
		currentPaths, err := sessionDeletePaths(ctx, item)
		if err != nil {
			return result, err
		}
		if strings.Join(currentPaths, "\x00") != strings.Join(plan.paths, "\x00") {
			return result, fmt.Errorf("会话文件集合已变化，请重新预览")
		}
		revision, err := pathsRevision(ctx, item.root, plan.paths)
		if err != nil {
			return result, err
		}
		if revision != plan.revision {
			return result, fmt.Errorf("会话在确认期间已变化，请停止原生会话并重新预览")
		}
		removed, err := removePaths(ctx, plan.paths)
		result.Committed = removed
		if err != nil {
			return result, err
		}
	}
	result.Committed = true
	result.Message = "会话记录已删除。共享索引未清理，原生客户端若仍显示摘要，请刷新核对。"
	s.mu.Lock()
	for key, candidate := range s.sessions {
		remove := key == id
		for _, path := range plan.paths {
			rel, err := filepath.Rel(path, candidate.Source)
			if err == nil && filepath.IsLocal(rel) {
				remove = true
			}
		}
		if remove {
			delete(s.sessions, key)
		}
	}
	s.mu.Unlock()
	return result, nil
}

func removePaths(ctx context.Context, paths []string) (bool, error) {
	removed := false
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		removed = true
		if err := os.RemoveAll(path); err != nil {
			return removed, fmt.Errorf("删除 %s 失败: %w", path, err)
		}
	}
	return removed, nil
}
