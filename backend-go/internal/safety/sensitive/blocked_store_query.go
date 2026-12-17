package sensitive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

const blockedLogColumns = `id, timestamp, api_type, block_type, rule_name,
	prompt_snippet, command, channel_name, model, request_id, conversation_id, created_at, ai_review_json, command_hash, hit_count, mask_ref,
	config_mode, stage, actual_action, mask_ref_kind, mask_ref_truncated`

const blockedLogSelect = `SELECT ` + blockedLogColumns + ` FROM blocked_logs`

const blockedLogGroupKeySQL = `CASE
	WHEN conversation_id <> '' THEN 'conversation:' || conversation_id
	WHEN request_id <> '' THEN 'request:' || request_id
	ELSE 'record:' || CAST(id AS TEXT)
END`

// List 按条件分页查询拦截记录。
func (s *BlockedStore) List(ctx context.Context, options BlockedLogListOptions) (BlockedLogPage, error) {
	if err := s.ensureOpen(); err != nil {
		return BlockedLogPage{}, err
	}
	return s.listEntries(ctx, options, "")
}

func (s *BlockedStore) listEntries(ctx context.Context, options BlockedLogListOptions, groupKey string) (BlockedLogPage, error) {
	options, err := normalizeBlockedLogListOptions(options)
	if err != nil {
		return BlockedLogPage{}, err
	}
	where, args := blockedLogWhere(options)
	label := "拦截记录"
	if groupKey != "" {
		label += "明细"
		if where == "" {
			where = " WHERE "
		} else {
			where += " AND "
		}
		where += blockedLogGroupKeySQL + " = ?"
		args = append(args, groupKey)
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocked_logs`+where, args...).Scan(&total); err != nil {
		return BlockedLogPage{}, fmt.Errorf("统计%s失败: %w", label, err)
	}

	args = append(args, options.PageSize, (options.Page-1)*options.PageSize)
	logs := make([]BlockedLog, 0, options.PageSize)
	if err := s.visitBlockedLogs(ctx, label, blockedLogSelect+where+` ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?`, args, func(entry BlockedLog) {
		logs = append(logs, entry)
	}); err != nil {
		return BlockedLogPage{}, err
	}
	return BlockedLogPage{Logs: logs, Total: total, Page: options.Page, PageSize: options.PageSize}, nil
}

// ListGrouped 按会话组分页，只返回组摘要（总数、类型集合、最新一条代表记录）。
// 组内明细由 ListGroupEntries 按需分页加载。
func (s *BlockedStore) ListGrouped(ctx context.Context, options BlockedLogListOptions) (BlockedLogGroupPage, error) {
	if err := s.ensureOpen(); err != nil {
		return BlockedLogGroupPage{}, err
	}
	options, err := normalizeBlockedLogListOptions(options)
	if err != nil {
		return BlockedLogGroupPage{}, err
	}
	where, args := blockedLogWhere(options)
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocked_logs`+where, args...).Scan(&total); err != nil {
		return BlockedLogGroupPage{}, fmt.Errorf("统计拦截记录失败: %w", err)
	}
	var totalGroups int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT `+blockedLogGroupKeySQL+`) FROM blocked_logs`+where, args...).Scan(&totalGroups); err != nil {
		return BlockedLogGroupPage{}, fmt.Errorf("统计拦截记录会话数失败: %w", err)
	}

	// GROUP_CONCAT 的 DISTINCT 聚合产出组内出现过的类型集合；
	// api_type 与 block_type 均为受限枚举值，不会包含分隔符逗号。
	queryArgs := append(append([]any(nil), args...), options.PageSize, (options.Page-1)*options.PageSize)
	rows, err := s.db.QueryContext(ctx, `WITH ranked AS (
		SELECT `+blockedLogGroupKeySQL+` AS group_key, timestamp, id, hit_count, api_type, block_type,
			ROW_NUMBER() OVER (PARTITION BY `+blockedLogGroupKeySQL+` ORDER BY timestamp DESC, id DESC) AS position
		FROM blocked_logs`+where+`
	)
	SELECT group_key, MAX(timestamp) AS latest, MAX(CASE WHEN position = 1 THEN id END) AS latest_id,
		COUNT(*), SUM(hit_count), GROUP_CONCAT(DISTINCT api_type), GROUP_CONCAT(DISTINCT block_type)
		FROM ranked GROUP BY group_key
		ORDER BY latest DESC, latest_id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return BlockedLogGroupPage{}, fmt.Errorf("查询拦截记录会话失败: %w", err)
	}
	page := BlockedLogGroupPage{
		Groups: make([]BlockedLogGroup, 0, options.PageSize), Total: total, TotalGroups: totalGroups,
		Page: options.Page, PageSize: options.PageSize,
	}
	latestIDs := make([]int64, 0, options.PageSize)
	for rows.Next() {
		var group BlockedLogGroup
		var latestID int64
		var latest string
		var apiTypes, blockTypes string
		if err := rows.Scan(&group.Key, &latest, &latestID, &group.Count, &group.HitCount, &apiTypes, &blockTypes); err != nil {
			_ = rows.Close()
			return BlockedLogGroupPage{}, fmt.Errorf("读取拦截记录会话失败: %w", err)
		}
		group.LatestTimestamp, err = time.Parse(blockedLogTimeLayout, latest)
		if err != nil {
			_ = rows.Close()
			return BlockedLogGroupPage{}, fmt.Errorf("解析拦截记录会话时间失败: %w", err)
		}
		group.APITypes = splitGroupConcatValues(apiTypes)
		group.BlockTypes = splitGroupConcatValues(blockTypes)
		page.Groups = append(page.Groups, group)
		latestIDs = append(latestIDs, latestID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return BlockedLogGroupPage{}, fmt.Errorf("读取拦截记录会话失败: %w", err)
	}
	if err := rows.Close(); err != nil {
		return BlockedLogGroupPage{}, fmt.Errorf("关闭拦截记录会话结果失败: %w", err)
	}
	if len(page.Groups) == 0 {
		return page, nil
	}

	latestLogs, err := s.blockedLogsByIDs(ctx, latestIDs)
	if err != nil {
		return BlockedLogGroupPage{}, err
	}
	for index, id := range latestIDs {
		if latest, ok := latestLogs[id]; ok {
			page.Groups[index].ConversationID = latest.ConversationID
			page.Groups[index].LatestLog = &latest
		}
	}
	return page, nil
}

// ListGroupEntries 分页返回单个组内命中过滤条件的明细记录。
// groupKey 是 ListGrouped 返回的组标识。
func (s *BlockedStore) ListGroupEntries(ctx context.Context, options BlockedLogListOptions, groupKey string) (BlockedLogPage, error) {
	if err := s.ensureOpen(); err != nil {
		return BlockedLogPage{}, err
	}
	groupKey = strings.TrimSpace(groupKey)
	if !validBlockedLogGroupKey(groupKey) {
		return BlockedLogPage{}, fmt.Errorf("%w: %q", ErrInvalidBlockedLogGroupKey, groupKey)
	}
	return s.listEntries(ctx, options, groupKey)
}

// blockedLogsByIDs 按 ID 批量读取记录，返回 ID 到记录的映射。
func (s *BlockedStore) blockedLogsByIDs(ctx context.Context, ids []int64) (map[int64]BlockedLog, error) {
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for index, id := range ids {
		placeholders[index] = "?"
		args[index] = id
	}
	result := make(map[int64]BlockedLog, len(ids))
	err := s.visitBlockedLogs(ctx, "拦截记录代表记录", blockedLogSelect+` WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args, func(entry BlockedLog) {
		result[entry.ID] = entry
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *BlockedStore) visitBlockedLogs(ctx context.Context, label, query string, args []any, accept func(BlockedLog)) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("查询%s失败: %w", label, err)
	}
	defer rows.Close()
	for rows.Next() {
		entry, err := scanBlockedLog(rows)
		if err != nil {
			return err
		}
		accept(entry)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("读取%s失败: %w", label, err)
	}
	return nil
}

// Get 返回指定 ID 的拦截记录。
func (s *BlockedStore) Get(ctx context.Context, id int64) (BlockedLog, bool, error) {
	if err := s.ensureOpen(); err != nil {
		return BlockedLog{}, false, err
	}
	if id <= 0 {
		return BlockedLog{}, false, fmt.Errorf("拦截记录 ID 必须大于 0")
	}
	entry, err := scanBlockedLog(s.db.QueryRowContext(ctx, blockedLogSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return BlockedLog{}, false, nil
	}
	if err != nil {
		return BlockedLog{}, false, err
	}
	return entry, true, nil
}

func blockedLogWhere(options BlockedLogListOptions) (string, []any) {
	conditions := make([]string, 0, 4)
	args := make([]any, 0, 4)
	if options.APIType != "" {
		conditions = append(conditions, "api_type = ?")
		args = append(args, options.APIType)
	}
	if options.BlockType != "" {
		conditions = append(conditions, "block_type = ?")
		args = append(args, options.BlockType)
	}
	if options.Category != "" {
		placeholders := make([]string, 0, len(blockCategoryTypes[options.Category]))
		for _, blockType := range blockCategoryTypes[options.Category] {
			placeholders = append(placeholders, "?")
			args = append(args, blockType)
		}
		conditions = append(conditions, "block_type IN ("+strings.Join(placeholders, ",")+")")
	}
	if options.Conversations != nil {
		if len(options.Conversations) == 0 {
			// 显式空集：不匹配任何记录（活跃会话为空时的语义）。
			conditions = append(conditions, "1=0")
		} else {
			placeholders := make([]string, 0, len(options.Conversations))
			for _, conversationID := range options.Conversations {
				placeholders = append(placeholders, "?")
				args = append(args, conversationID)
			}
			conditions = append(conditions, "conversation_id IN ("+strings.Join(placeholders, ",")+")")
		}
	}
	if !options.From.IsZero() {
		conditions = append(conditions, "timestamp >= ?")
		args = append(args, options.From.Format(blockedLogTimeLayout))
	}
	if !options.To.IsZero() {
		conditions = append(conditions, "timestamp <= ?")
		args = append(args, options.To.Format(blockedLogTimeLayout))
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

func scanBlockedLog(scanner sqlitedb.Scanner) (BlockedLog, error) {
	var entry BlockedLog
	var timestamp string
	var createdAt string
	var reviewJSON string
	var truncated int
	if err := scanner.Scan(&entry.ID, &timestamp, &entry.APIType, &entry.BlockType, &entry.RuleName,
		&entry.PromptSnippet, &entry.Command, &entry.ChannelName, &entry.Model, &entry.RequestID, &entry.ConversationID, &createdAt, &reviewJSON, &entry.CommandHash, &entry.HitCount, &entry.MaskRef,
		&entry.ConfigMode, &entry.Stage, &entry.ActualAction, &entry.MaskRefKind, &truncated); err != nil {
		return BlockedLog{}, err
	}
	entry.MaskRefTruncated = truncated != 0
	entry.CanReveal = strings.TrimSpace(entry.MaskRef) != ""
	if entry.MaskRefKind == "" && entry.CanReveal {
		entry.MaskRefKind = RevealRefKind(entry.MaskRef)
	}
	if reviewJSON != "" {
		if err := json.Unmarshal([]byte(reviewJSON), &entry.AIReview); err != nil {
			return BlockedLog{}, fmt.Errorf("解析命令 AI 复核记录失败: %w", err)
		}
	}
	var err error
	entry.Timestamp, err = time.Parse(blockedLogTimeLayout, timestamp)
	if err != nil {
		return BlockedLog{}, fmt.Errorf("解析拦截时间失败: %w", err)
	}
	entry.CreatedAt, err = time.Parse(blockedLogTimeLayout, createdAt)
	if err != nil {
		return BlockedLog{}, fmt.Errorf("解析创建时间失败: %w", err)
	}
	return entry, nil
}

// RevealRefKind 仅按实际引用辨别来源。混合或未知引用不声称属于同一种类型。
func RevealRefKind(refs string) string {
	var kind string
	for ref := range strings.SplitSeq(refs, "\n") {
		ref = strings.TrimSpace(ref)
		var current string
		switch {
		case ref == "":
			continue
		case strings.HasPrefix(ref, auditSecretRefPrefix):
			current = MaskRefKindAudit
		case strings.HasPrefix(ref, "MASKED_"):
			current = MaskRefKindMask
		default:
			return ""
		}
		if kind != "" && current != kind {
			return ""
		}
		kind = current
	}
	return kind
}

// splitGroupConcatValues 拆分 SQLite GROUP_CONCAT 的逗号拼接结果。
// api_type 与 block_type 均为受限枚举值，不会包含逗号。
func splitGroupConcatValues(value string) []string {
	if value == "" {
		return []string{}
	}
	return strings.Split(value, ",")
}

// validBlockedLogGroupKey 校验组标识格式（conversation:/request:/record: 前缀）。
func validBlockedLogGroupKey(value string) bool {
	if value == "" || len(value) > 300 {
		return false
	}
	prefix, rest, found := strings.Cut(value, ":")
	if !found || rest == "" {
		return false
	}
	switch prefix {
	case "conversation", "request", "record":
		return true
	default:
		return false
	}
}
