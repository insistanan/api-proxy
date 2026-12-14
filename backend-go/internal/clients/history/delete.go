package history

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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
	Backup    string `json:"backup"`
	Undo      string `json:"undo,omitempty"`
	Committed bool   `json:"committed"`
}

type deletePlan struct {
	item     Session
	paths    []string
	revision string
	created  time.Time
}

type movedPath struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type deleteReceipt struct {
	Agent     string       `json:"agent"`
	SessionID string       `json:"sessionId"`
	Database  string       `json:"database,omitempty"`
	Tables    []savedTable `json:"tables,omitempty"`
	Paths     []movedPath  `json:"paths,omitempty"`
	Backup    string       `json:"-"`
	root      string
	digest    string
	revision  string
	committed bool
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
		Message: "仅处理此会话及其专属附件；先保存可恢复备份，不清理共享索引、项目或插件配置。请先在原生客户端停止此会话；确认后若记录有变化将拒绝删除。",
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
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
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

func writeReceipt(receipt *deleteReceipt) error {
	raw, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	if len(raw) > maxSourceBytes {
		return fmt.Errorf("恢复备份超过 64 MiB，请在原生客户端处理")
	}
	file, err := os.OpenFile(filepath.Join(receipt.Backup, "receipt.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(raw)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	receipt.digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	return nil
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
	backupRoot := filepath.Join(item.root, ".api-proxy-trash")
	if err := os.MkdirAll(backupRoot, 0700); err != nil {
		return DeleteResult{}, err
	}
	if info, err := os.Lstat(backupRoot); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return DeleteResult{}, fmt.Errorf("备份目录必须为来源中的真实目录")
	}
	if err := agentpaths.Within(item.root, backupRoot); err != nil {
		return DeleteResult{}, err
	}
	backup := filepath.Join(backupRoot, uuid.NewString())
	if err := os.Mkdir(backup, 0700); err != nil {
		return DeleteResult{}, err
	}
	receipt := &deleteReceipt{Agent: item.Agent, SessionID: item.ID, Backup: backup, root: item.root}
	result := DeleteResult{Backup: backup}
	defer s.invalidateHistory(item.Agent)
	if item.Agent == "opencode" && item.schema != "legacy" {
		receipt.Database = item.Source
		if err := deleteOpenCode(ctx, item, plan.revision, receipt); err != nil {
			result.Committed = receipt.committed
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
		backupPaths := []string{}
		for index, path := range plan.paths {
			target := filepath.Join(backup, fmt.Sprintf("%03d-%s", index, filepath.Base(path)))
			receipt.Paths = append(receipt.Paths, movedPath{From: path, To: target})
			backupPaths = append(backupPaths, target)
		}
		if err := writeReceipt(receipt); err != nil {
			return result, err
		}
		moved, err := movePaths(ctx, receipt.Paths)
		if err != nil {
			result.Committed = moved
			return result, err
		}
		result.Committed = true
		// 用户取消只停止请求，已经移走的备份必须保留；自动撤销仅接收完整校验的备份。
		receipt.revision, err = pathsRevision(context.WithoutCancel(ctx), backup, backupPaths)
		if err != nil {
			return result, fmt.Errorf("会话已移入备份，但备份校验失败，请人工核对 %s: %w", backup, err)
		}
	}
	result.Committed = true
	result.Message = "会话记录已移除，备份已保留。共享索引未清理，原生客户端若仍显示摘要，请刷新核对。可在当前后端进程内撤销；重启后备份仍保存在磁盘。"
	undo := uuid.NewString()
	result.Undo = undo
	// 行备份保留在磁盘；撤销索引只保留路径和摘要，避免大批删除放大内存。
	receipt.Tables = nil
	s.mu.Lock()
	s.undo[undo] = receipt
	for key, candidate := range s.sessions {
		remove := key == id
		for _, path := range plan.paths {
			rel, err := filepath.Rel(path, candidate.Source)
			if err == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)) {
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

func movePaths(ctx context.Context, paths []movedPath) (bool, error) {
	for i, path := range paths {
		if err := ctx.Err(); err != nil {
			return i > 0, rollbackMoves(paths[:i], err)
		}
		if err := moveExclusive(path.From, path.To); err != nil {
			return i > 0, rollbackMoves(paths[:i], err)
		}
	}
	return len(paths) > 0, nil
}

func rollbackMoves(paths []movedPath, cause error) error {
	for index := len(paths) - 1; index >= 0; index-- {
		path := paths[index]
		if _, err := os.Lstat(path.From); !errors.Is(err, os.ErrNotExist) {
			cause = errors.Join(cause, fmt.Errorf("回退目标已存在或不可访问，请人工恢复备份: %s", path.To))
			continue
		}
		if err := moveExclusive(path.To, path.From); err != nil {
			cause = errors.Join(cause, fmt.Errorf("回退失败，备份位于 %s: %w", path.To, err))
		}
	}
	return cause
}

func (s *Service) UndoDelete(ctx context.Context, token string) (DeleteResult, error) {
	if err := s.lockLoadGate(ctx); err != nil {
		return DeleteResult{}, err
	}
	defer s.unlockLoadGate()
	s.mu.Lock()
	receipt := s.undo[token]
	s.mu.Unlock()
	if receipt == nil {
		return DeleteResult{}, fmt.Errorf("撤销记录已失效，请依据磁盘备份人工恢复")
	}
	result := DeleteResult{Backup: receipt.Backup}
	if err := agentpaths.Within(receipt.root, receipt.Backup); err != nil {
		return result, err
	}
	defer s.invalidateHistory(receipt.Agent)
	if receipt.Database != "" {
		path := filepath.Join(receipt.Backup, "receipt.json")
		if err := agentpaths.Within(receipt.Backup, path); err != nil {
			return result, err
		}
		raw, err := readBoundedFile(path)
		if err != nil {
			return result, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(raw)) != receipt.digest {
			return result, fmt.Errorf("恢复备份已被外部修改，拒绝自动恢复")
		}
		var saved deleteReceipt
		if err := json.Unmarshal(raw, &saved); err != nil {
			return result, err
		}
		saved.root, saved.Backup = receipt.root, receipt.Backup
		if err := restoreOpenCode(ctx, &saved); err != nil {
			result.Committed = saved.committed
			return result, err
		}
	} else {
		backupPaths := []string{}
		for _, path := range receipt.Paths {
			if _, err := os.Lstat(path.From); !errors.Is(err, os.ErrNotExist) {
				return result, fmt.Errorf("原位置已存在或不可访问，拒绝覆盖: %s", path.From)
			}
			if err := agentpaths.Within(receipt.root, filepath.Dir(path.From)); err != nil {
				return result, err
			}
			if err := agentpaths.Within(receipt.Backup, path.To); err != nil {
				return result, err
			}
			backupPaths = append(backupPaths, path.To)
		}
		revision, err := pathsRevision(ctx, receipt.Backup, backupPaths)
		if err != nil {
			return result, err
		}
		if revision != receipt.revision {
			return result, fmt.Errorf("备份文件已被外部修改，拒绝自动恢复")
		}
		undoPaths := make([]movedPath, 0, len(receipt.Paths))
		for _, path := range receipt.Paths {
			undoPaths = append(undoPaths, movedPath{From: path.To, To: path.From})
		}
		restored, err := movePaths(ctx, undoPaths)
		if err != nil {
			result.Committed = restored
			return result, err
		}
	}
	s.mu.Lock()
	delete(s.undo, token)
	s.mu.Unlock()
	result.Committed = true
	result.Message = "会话已恢复，原有同名记录未被覆盖。"
	return result, nil
}
