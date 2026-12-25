package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

const (
	defaultCachedRecords = 128
	defaultCacheBytes    = 2 << 20
)

const storedColumns = `c.id, c.identity_key, c.api_kind, c.name, c.last_model, c.last_resolved_model,
 c.first_prompt, c.prompts_json, c.stream, c.first_seen_at, c.last_seen_at, c.last_request_at,
 c.last_completed_at, c.request_count, c.error_count, c.last_error, c.route_override_json,
 c.last_resolved_json, c.image_fingerprints_json`

// lineageScanner 复用记录解码；同一条查询读取关联信息，避免单连接内嵌套查询。
type lineageScanner struct {
	row     sqlitedb.Scanner
	lineage *lineageState
	updated int64
}

func (s *lineageScanner) Scan(dest ...any) error {
	l := s.lineage
	return s.row.Scan(append(dest, &l.ClientFamily, &l.IdentitySource, &l.ScopeHash,
		&l.LaneHash, &l.FrontierHash, &l.FrontierDepth, &l.ParentConversationID, &s.updated)...)
}

func (s *SQLiteStore) loadRecords(ctx context.Context, where string, args ...any) ([]*Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+storedColumns+`,
 COALESCE(l.client_family, ''), COALESCE(l.identity_source, ''), COALESCE(l.scope_hash, ''),
 COALESCE(l.lane_hash, ''), COALESCE(l.frontier_hash, ''), COALESCE(l.frontier_depth, 0),
 COALESCE(l.parent_conversation_id, ''), COALESCE(l.updated_at, 0)
 FROM conversations c LEFT JOIN conversation_lineages l ON l.conversation_id = c.id `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("读取持久化对话失败: %w", err)
	}
	return sqlitedb.CollectRows(rows, []*Record{}, func(row sqlitedb.Scanner, target **Record) error {
		var lineage lineageState
		scan := &lineageScanner{row: row, lineage: &lineage}
		rec, err := scanRecord(scan)
		if err != nil {
			return fmt.Errorf("解析持久化对话失败: %w", err)
		}
		lineage.UpdatedAt = unixTime(scan.updated)
		rec.lineage = lineage
		rec.ClientFamily, rec.IdentitySource, rec.ParentConversationID = lineage.ClientFamily, lineage.IdentitySource, lineage.ParentConversationID
		normalizeRecordPrompts(rec)
		*target = rec
		return nil
	})
}

func observationKeys(obs Observation) []string {
	key := buildExplicitIdentityKey(obs)
	if key == "" {
		return nil
	}
	root := firstNonEmpty(obs.Identity.ExplicitID, obs.ConversationID)
	keys := []string{key, key + "|lane:" + shortIdentityHash(obs.Identity.LaneHash), explicitIdentityKey(obs.APIKind, root)}
	if obs.Identity.ParentAgentID != "" {
		keys = append(keys, encodeExplicitIdentity(obs.APIKind, root, obs.Identity.ParentAgentID))
	}
	return keys
}

func (r *Registry) prepareObservationLocked(ctx context.Context, obs Observation) error {
	if r.store == nil {
		return nil
	}
	key := buildExplicitIdentityKey(obs)
	if rec := r.records[r.identityIndex[key]]; key != "" && rec != nil && !shouldSplitCursorLane(rec, obs) {
		return nil
	}
	obsKeys := observationKeys(obs)
	if len(obsKeys) == 0 && len(obs.Transcript.PrefixHashes) == 0 {
		return nil
	}
	keys, err := json.Marshal(obsKeys)
	if err != nil {
		return err
	}
	hashes, err := json.Marshal(obs.Transcript.PrefixHashes)
	if err != nil {
		return err
	}
	where := `WHERE c.id IN (
 SELECT id FROM conversations WHERE identity_key IN (SELECT value FROM json_each(?))
 UNION SELECT conversation_id FROM conversation_aliases WHERE alias_key IN (SELECT value FROM json_each(?))
 UNION SELECT cl.conversation_id FROM conversation_lineages cl JOIN json_each(?) p
 ON cl.frontier_depth = CAST(p.key AS INTEGER) + 1 AND cl.frontier_hash = p.value
 WHERE cl.client_family = ?
 ) AND c.api_kind = ?`
	records, err := r.store.loadRecords(ctx, where, string(keys), string(keys), string(hashes), normalizeClientFamily(obs.Identity.ClientFamily), firstNonEmpty(obs.APIKind, "unknown"))
	if err != nil {
		return err
	}
	for _, rec := range records {
		r.cacheRecordLocked(rec)
	}
	if len(obsKeys) == 0 {
		return nil
	}
	rows, err := r.store.db.QueryContext(ctx, `SELECT alias_key, conversation_id FROM conversation_aliases WHERE alias_key IN (SELECT value FROM json_each(?))`, string(keys))
	if err != nil {
		return fmt.Errorf("读取对话别名失败: %w", err)
	}
	return sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var alias, id string
		if err := row.Scan(&alias, &id); err != nil {
			return err
		}
		if r.records[id] != nil {
			r.identityIndex[alias] = id
		}
		return nil
	})
}

func (r *Registry) cacheRecordLocked(rec *Record) {
	if r.records[rec.ID] != nil {
		return
	}
	r.records[rec.ID] = rec
	r.identityIndex[rec.identityKey] = rec.ID
	r.indexLineageLocked(rec)
}

func (r *Registry) loadRecordLocked(ctx context.Context, id string) (*Record, error) {
	if r.stopped {
		return nil, fmt.Errorf("对话注册表已停止")
	}
	if rec := r.records[id]; rec != nil {
		return rec, nil
	}
	if r.store == nil {
		return nil, nil
	}
	records, err := r.store.loadRecords(ctx, "WHERE c.id = ?", id)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, nil
	}
	r.cacheRecordLocked(records[0])
	return records[0], nil
}

func recordCacheBytes(rec *Record) int {
	n := 1024 + len(rec.ID) + len(rec.identityKey) + len(rec.Name) + len(rec.FirstPrompt) + len(rec.LastError)
	n += len(rec.APIKind) + len(rec.LastModel) + len(rec.LastResolvedModel) + len(rec.ClientFamily) + len(rec.IdentitySource) + len(rec.ParentConversationID)
	n += len(rec.LastDelivered.Kind) + len(rec.LastDelivered.ChannelID) + len(rec.LastDelivered.ChannelName) + len(rec.LastDelivered.Model)
	n += len(rec.lineage.ClientFamily) + len(rec.lineage.IdentitySource) + len(rec.lineage.ScopeHash) + len(rec.lineage.LaneHash) + len(rec.lineage.FrontierHash) + len(rec.lineage.ParentConversationID)
	if rec.RouteOverride != nil {
		n += len(rec.RouteOverride.Kind) + len(rec.RouteOverride.ChannelName)
	}
	if rec.LastResolved != nil {
		n += len(rec.LastResolved.Kind) + len(rec.LastResolved.ChannelName)
	}
	for _, value := range rec.Prompts {
		n += len(value) + 16
	}
	for _, value := range rec.ImageFingerprints {
		n += len(value) + 16
	}
	return n
}

// trimCacheLocked 只淘汰已落库且不在发送的记录；磁盘历史、路由和别名保持完整。
// 活跃请求与落库失败的记录必须保留，不能为了内存预算丢失状态。
func (r *Registry) trimCacheLocked() {
	if r.store == nil {
		return
	}
	if len(r.identityIndex) > len(r.records) {
		for key, id := range r.identityIndex {
			if rec := r.records[id]; rec == nil || key != rec.identityKey {
				delete(r.identityIndex, key)
			}
		}
	}
	total := 0
	for _, rec := range r.records {
		total += recordCacheBytes(rec)
	}
	if len(r.records) <= r.maxCachedRecords && total <= r.maxCacheBytes {
		return
	}
	candidates := make([]*Record, 0, len(r.records))
	for _, rec := range r.records {
		if rec.ActiveRequests == 0 && !rec.stateDirty {
			candidates = append(candidates, rec)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].LastSeenAt.Before(candidates[j].LastSeenAt) })
	for _, rec := range candidates {
		if len(r.records) <= r.maxCachedRecords && total <= r.maxCacheBytes {
			break
		}
		delete(r.records, rec.ID)
		delete(r.identityIndex, rec.identityKey)
		r.unindexLineageLocked(rec)
		total -= recordCacheBytes(rec)
	}
}

// 保持独立构造入口与共享连接入口的生命周期一致。
func NewPersistentRegistryWithDB(db *sql.DB, cleanupInterval ...func() time.Duration) (*Registry, error) {
	store, err := newSQLiteStore(db)
	if err != nil {
		return nil, err
	}
	return newPersistentRegistry(store, cleanupInterval...)
}

func newPersistentRegistry(store *SQLiteStore, cleanupInterval ...func() time.Duration) (*Registry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.purgeExpired(ctx, time.Now().Add(-defaultMaxIdle), nil, nil); err != nil {
		return nil, fmt.Errorf("清理过期对话失败: %w", err)
	}
	return newRegistry(store, cleanupInterval...), nil
}

func matchRecordQuery(rec *Record, query string) bool {
	values := []string{rec.ID, rec.Name, rec.APIKind, rec.LastModel, rec.LastResolvedModel, rec.FirstPrompt, rec.LastError, rec.RouteOverrideString()}
	values = append(values, rec.Prompts...)
	if rec.LastResolved != nil {
		values = append(values, rec.LastResolved.ChannelName)
	}
	for _, value := range values {
		if strings.Contains(strings.ToLower(value), query) {
			return true
		}
	}
	return false
}
