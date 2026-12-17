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

const (
	BlockTypeSensitiveWord = "sensitive_word"
	BlockTypeSensitiveInfo = "sensitive_info"
	BlockTypeCredential    = "credential"
	BlockTypeDangerousCmd  = "dangerous_cmd"
	BlockTypeWhitelist     = "whitelist"
	// BlockTypeDangerousCmdAI 危险命令经 AI 闸门判定后的拦截
	//（AI 判危险且用户未放行 / AI 失败保守拦截 / 事后否决）。
	BlockTypeDangerousCmdAI = "dangerous_cmd_ai"
	// BlockTypeDangerousCmdAllow 危险命令经 AI 闸门放行的审计事件
	//（语义对齐 BlockTypeWhitelist 的"已放行"条目）。
	BlockTypeDangerousCmdAllow = "dangerous_cmd_allow"
	BlockTypeSemanticObserve   = "semantic_observe" // 兼容已有的审计记录。
	// BlockTypeAllowlist 字符串级放行字面量命中的审计事件（整段相等跳过检测）。
	BlockTypeAllowlist = "allowlist"
	// BlockTypeCustomRule 自定义规则可逆脱敏的审计事件（占位符已替换）。
	BlockTypeCustomRule = "custom_rule"
	// BlockTypeRestoreMiss 还原时遇到持久库中不存在的占位符（如重启后密钥
	// 已轮换），原样下发的留痕事件。
	BlockTypeRestoreMiss = "restore_miss"

	defaultBlockedLogPageSize = 20
	maxBlockedLogPageSize     = 100
	maxPromptSnippetRunes     = 500
	blockedLogTimeLayout      = "2006-01-02T15:04:05.000000000Z07:00"
)

var ErrBlockedStoreClosed = errors.New("拦截记录存储已关闭")

// ErrInvalidBlockedLogGroupKey 表示调用方传入的组标识格式非法。
var ErrInvalidBlockedLogGroupKey = errors.New("无效的拦截记录组标识")

// CommandAIReview 保存模型的实际复核结论，独立于最终的名单/人工裁决。
// RequestID 指向日志库中的内部模型调用；复用结论时仍指向原复核记录。
type CommandAIReview struct {
	RequestID   string `json:"requestId"`
	Model       string `json:"model,omitempty"`
	ChannelName string `json:"channelName,omitempty"`
	Verdict     string `json:"verdict"`
	Reason      string `json:"reason"`
	DurationMs  int64  `json:"durationMs"`
	Reused      bool   `json:"reused,omitempty"`
}

// BlockedLog 表示一次内容安全拦截或掩码事件。
// 除历史兼容字段外，新记录还显式保存配置模式、发生阶段与实际动作：
// 展示与筛选以这些字段为准，不再从摘要首行的文案推断处置结果。
type BlockedLog struct {
	ID             int64     `json:"id"`
	Timestamp      time.Time `json:"timestamp"`
	APIType        string    `json:"apiType"`
	BlockType      string    `json:"blockType"`
	RuleName       string    `json:"ruleName,omitempty"`
	PromptSnippet  string    `json:"promptSnippet,omitempty"`
	Command        string    `json:"command,omitempty"`
	CommandHash    string    `json:"commandHash,omitempty"`
	ChannelName    string    `json:"channelName,omitempty"`
	Model          string    `json:"model,omitempty"`
	RequestID      string    `json:"requestId,omitempty"`
	ConversationID string    `json:"conversationId,omitempty"`
	HitCount       int64     `json:"hitCount"`
	MaskRef        string    `json:"-"`
	CanReveal      bool      `json:"canReveal"`
	// ConfigMode 是当时生效的处置模式（block / mask / audit），响应工具参数检查等
	// 只留痕的场景与配置模式可能不同，需与 ActualAction 一起判断。
	ConfigMode string `json:"configMode,omitempty"`
	// Stage 是命中发生的阶段：request（请求前检查）或 response（响应检查）。
	Stage string `json:"stage,omitempty"`
	// ActualAction 是这次命中实际执行的动作：blocked（拒绝）、masked（已改写为占位符）、
	// audited（仅记录，未改写或拒绝）、allowed（放行）。
	ActualAction string `json:"actualAction,omitempty"`
	// MaskRefKind 说明 MaskRef 的来源：mask（可还原映射，仅当前会话可还原）
	// 或 audit（独立加密审计引用，永不参与还原）。
	MaskRefKind string `json:"maskRefKind,omitempty"`
	// MaskRefTruncated 表示命中的原文引用超过单条记录上限，只保留了前若干项。
	MaskRefTruncated bool `json:"maskRefTruncated,omitempty"`
	// 原始位置仅供写入时计算聚合键。动态字段名不得写入普通摘要。
	Source        string           `json:"-"`
	Path          string           `json:"-"`
	ContentDigest [32]byte         `json:"-"`
	CreatedAt     time.Time        `json:"createdAt"`
	AIReview      *CommandAIReview `json:"aiReview,omitempty"`
}

// 实际动作与发生阶段的受限取值，写入与前端展示共用，避免两侧枚举漂移。
const (
	BlockedLogActionBlocked    = "blocked"
	BlockedLogActionMasked     = "masked"
	BlockedLogActionAudited    = "audited"
	BlockedLogActionAllowed    = "allowed"
	BlockedLogActionUnmodified = "unmodified"

	MaxAuditRefsPerEvent = 16

	BlockedLogStageRequest  = "request"
	BlockedLogStageResponse = "response"

	MaskRefKindMask  = "mask"
	MaskRefKindAudit = "audit"
)

// 危险命令类拦截类别（拦截记录页「危险命令相关」筛选项）：
// 覆盖纯规则拦截、AI 闸门拦截与 AI 闸门放行三类事件。
const BlockCategoryDangerousCmd = "dangerous_cmd"

var blockCategoryTypes = map[string][]string{
	BlockCategoryDangerousCmd: {BlockTypeDangerousCmd, BlockTypeDangerousCmdAI, BlockTypeDangerousCmdAllow, BlockTypeSemanticObserve},
}

// BlockedLogListOptions 描述拦截记录的筛选与分页参数。
type BlockedLogListOptions struct {
	APIType   string
	BlockType string
	// Category 是按类别聚合的多类型筛选（如 dangerous_cmd 命中
	// dangerous_cmd / dangerous_cmd_ai / dangerous_cmd_allow），
	// 与 BlockType 互斥使用，同时给出时返回错误。
	Category string
	// Conversations 限定会话范围（如「活跃会话」筛选取当前活跃会话 ID 集）。
	// 非 nil 且为空切片时匹配不到任何记录。
	Conversations []string
	From          time.Time
	To            time.Time
	Page          int
	PageSize      int
}

// BlockedLogPage 是分页查询结果。
type BlockedLogPage struct {
	Logs     []BlockedLog `json:"logs"`
	Total    int64        `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"pageSize"`
}

// BlockedLogGroup 表示同一会话下的全部内容安全事件。没有会话 ID 的旧记录
// 只按请求 ID 合并；请求 ID 也缺失时每条记录保持独立。
// 列表接口只返回组摘要与组内最新一条代表记录，组内明细通过
// ListGroupEntries 按需分页加载，避免大组全量传输导致前端卡死。
type BlockedLogGroup struct {
	Key             string      `json:"key"`
	ConversationID  string      `json:"conversationId,omitempty"`
	LatestTimestamp time.Time   `json:"latestTimestamp"`
	Count           int64       `json:"count"`
	HitCount        int64       `json:"hitCount"`
	APITypes        []string    `json:"apiTypes"`
	BlockTypes      []string    `json:"blockTypes"`
	LatestLog       *BlockedLog `json:"latestLog,omitempty"`
}

// BlockedLogGroupPage 按会话分页。Total 是命中过滤条件的记录总数，
// TotalGroups 是分页使用的会话组总数。
type BlockedLogGroupPage struct {
	Groups      []BlockedLogGroup `json:"groups"`
	Total       int64             `json:"total"`
	TotalGroups int64             `json:"totalGroups"`
	Page        int               `json:"page"`
	PageSize    int               `json:"pageSize"`
}

// BlockedStore 使用独立 blocked_logs 表持久化内容安全事件。
type BlockedStore struct{ auditDB }

// NewBlockedStore 创建并初始化拦截记录存储。
func NewBlockedStore(path string) (*BlockedStore, error) {
	store, err := sqlitedb.OpenInitialized(path, NewBlockedStoreWithDB)
	if err == nil {
		store.ownsDB = true
	}
	return store, err
}

// NewBlockedStoreWithDB 借用共享连接，Close 不关闭底层数据库。
func NewBlockedStoreWithDB(db *sql.DB) (*BlockedStore, error) {
	store := &BlockedStore{auditDB: auditDB{db: db}}
	if err := store.initSchema(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *BlockedStore) initSchema() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS blocked_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			timestamp TEXT NOT NULL,
			api_type TEXT NOT NULL,
			block_type TEXT NOT NULL,
			rule_name TEXT NOT NULL DEFAULT '',
			prompt_snippet TEXT NOT NULL DEFAULT '',
			channel_name TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			request_id TEXT NOT NULL DEFAULT '',
			conversation_id TEXT NOT NULL DEFAULT '',
			repeat_key TEXT NOT NULL DEFAULT '',
			hit_count INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL
		)`); err != nil {
		return fmt.Errorf("初始化拦截记录表失败: %w", err)
	}
	if err := s.ensureTextFields("blocked_logs",
		auditTextField{"conversation_id", "迁移拦截记录会话字段失败"},
		auditTextField{"command", "迁移拦截记录命令字段失败"},
		auditTextField{"ai_review_json", "迁移命令 AI 复核记录失败"},
		auditTextField{"command_hash", "迁移命令授权身份失败"},
		auditTextField{"mask_ref", "迁移脱敏记录引用失败"},
		auditTextField{"repeat_key", "迁移拦截记录重复键失败"},
		auditTextField{"config_mode", "迁移拦截记录配置模式失败"},
		auditTextField{"stage", "迁移拦截记录发生阶段失败"},
		auditTextField{"actual_action", "迁移拦截记录实际动作失败"},
		auditTextField{"mask_ref_kind", "迁移拦截记录引用类型失败"},
	); err != nil {
		return err
	}
	if _, err := sqlitedb.EnsureColumn(context.Background(), s.db, "blocked_logs", "hit_count", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return fmt.Errorf("迁移拦截记录命中次数失败: %w", err)
	}
	if _, err := sqlitedb.EnsureColumn(context.Background(), s.db, "blocked_logs", "mask_ref_truncated", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("迁移拦截记录引用截断标记失败: %w", err)
	}
	if err := s.initBlockedRepeats(); err != nil {
		return err
	}
	return s.initStatements("初始化拦截记录表失败",
		`CREATE INDEX IF NOT EXISTS idx_blocked_logs_timestamp ON blocked_logs(timestamp DESC, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_blocked_logs_type_timestamp ON blocked_logs(block_type, timestamp DESC, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_blocked_logs_api_timestamp ON blocked_logs(api_type, timestamp DESC, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_blocked_logs_conversation_timestamp ON blocked_logs(conversation_id, timestamp DESC, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_blocked_logs_unassigned_request ON blocked_logs(request_id) WHERE conversation_id = ''`,
		`DROP TRIGGER IF EXISTS blocked_logs_capacity`,
		`CREATE TRIGGER IF NOT EXISTS blocked_logs_limit AFTER INSERT ON blocked_logs
			WHEN NEW.id > 100000 AND (SELECT COUNT(*) FROM blocked_logs) > 100000
			BEGIN
				DELETE FROM blocked_logs WHERE id = (SELECT id FROM blocked_logs ORDER BY timestamp, id LIMIT 1);
			END`,
	)
}

// Record 写入一条拦截记录并返回持久化后的数据。
func (s *BlockedStore) Record(ctx context.Context, entry BlockedLog) (BlockedLog, error) {
	if err := s.ensureOpen(); err != nil {
		return BlockedLog{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return recordBlockedLog(ctx, entry, func(ctx context.Context, args ...any) *sql.Row {
		return s.db.QueryRowContext(ctx, insertBlockedLogSQL, args...)
	})
}

const insertBlockedLogSQL = `INSERT INTO blocked_logs (
	timestamp, api_type, block_type, rule_name, prompt_snippet, command, channel_name, model, request_id, conversation_id, created_at, ai_review_json, command_hash, repeat_key, mask_ref,
	config_mode, stage, actual_action, mask_ref_kind, mask_ref_truncated
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(conversation_id, repeat_key) WHERE conversation_id <> '' AND repeat_key <> '' DO UPDATE SET
	request_id = CASE WHEN excluded.timestamp >= timestamp THEN excluded.request_id ELSE request_id END,
	mask_ref = CASE WHEN excluded.timestamp >= timestamp THEN excluded.mask_ref ELSE mask_ref END,
	config_mode = CASE WHEN excluded.timestamp >= timestamp THEN excluded.config_mode ELSE config_mode END,
	stage = CASE WHEN excluded.timestamp >= timestamp THEN excluded.stage ELSE stage END,
	actual_action = CASE WHEN excluded.timestamp >= timestamp THEN excluded.actual_action ELSE actual_action END,
	mask_ref_kind = CASE WHEN excluded.timestamp >= timestamp THEN excluded.mask_ref_kind ELSE mask_ref_kind END,
	mask_ref_truncated = CASE WHEN excluded.timestamp >= timestamp THEN excluded.mask_ref_truncated ELSE mask_ref_truncated END,
	prompt_snippet = CASE WHEN excluded.timestamp >= timestamp THEN excluded.prompt_snippet ELSE prompt_snippet END,
	timestamp = MAX(timestamp, excluded.timestamp),
	hit_count = hit_count + 1
RETURNING ` + blockedLogColumns

// RecordBatch 在一个事务内写入完整批次，失败时不保留该批次的部分记录。
func (s *BlockedStore) RecordBatch(ctx context.Context, entries []BlockedLog) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if len(entries) > 256 {
		return fmt.Errorf("单批安全审计超过 256 条上限")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始安全审计事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Sensitive")
	statement, err := tx.PrepareContext(ctx, insertBlockedLogSQL)
	if err != nil {
		return fmt.Errorf("准备安全审计批次失败: %w", err)
	}
	defer statement.Close()
	for _, entry := range entries {
		if _, err := recordBlockedLog(ctx, entry, statement.QueryRowContext); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交安全审计批次失败: %w", err)
	}
	return nil
}

func recordBlockedLog(ctx context.Context, entry BlockedLog, query func(context.Context, ...any) *sql.Row) (BlockedLog, error) {
	entry, err := normalizeBlockedLog(entry)
	if err != nil {
		return BlockedLog{}, err
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	} else {
		entry.Timestamp = entry.Timestamp.UTC()
	}
	entry.CreatedAt = time.Now().UTC()
	reviewJSON := ""
	if entry.AIReview != nil {
		encoded, err := json.Marshal(entry.AIReview)
		if err != nil {
			return BlockedLog{}, fmt.Errorf("序列化命令 AI 复核记录失败: %w", err)
		}
		reviewJSON = string(encoded)
	}
	stored, err := scanBlockedLog(query(ctx,
		entry.Timestamp.Format(blockedLogTimeLayout), entry.APIType, entry.BlockType, entry.RuleName,
		entry.PromptSnippet, entry.Command, entry.ChannelName, entry.Model, entry.RequestID, entry.ConversationID, entry.CreatedAt.Format(blockedLogTimeLayout), reviewJSON, entry.CommandHash, blockedLogRepeatKey(entry), entry.MaskRef,
		entry.ConfigMode, entry.Stage, entry.ActualAction, entry.MaskRefKind, boolToInt(entry.MaskRefTruncated),
	))
	if err != nil {
		return BlockedLog{}, fmt.Errorf("写入或更新拦截记录失败: %w", err)
	}
	return stored, nil
}

// AssignConversation 将同一 HTTP 请求已经写入的内容安全事件关联到内部会话。
// 仅补空值，防止重试或错误调用把已归属的记录迁移到其他会话。
func (s *BlockedStore) AssignConversation(ctx context.Context, requestID, conversationID string) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	requestID = strings.TrimSpace(requestID)
	conversationID = strings.TrimSpace(conversationID)
	if requestID == "" {
		return fmt.Errorf("关联拦截记录时请求 ID 不能为空")
	}
	if conversationID == "" {
		return fmt.Errorf("关联拦截记录时会话 ID 不能为空")
	}
	if len([]rune(requestID)) > 256 || len([]rune(conversationID)) > 256 {
		return fmt.Errorf("关联拦截记录的请求 ID 或会话 ID 不能超过 256 个字符")
	}
	return sqlitedb.WithWriteTx(ctx, s.db, "BlockedLogs", func(tx *sql.Tx) error {
		return assignBlockedLogs(ctx, tx, requestID, conversationID)
	})
}

// Delete 删除指定 ID 的拦截记录。
func (s *BlockedStore) Delete(ctx context.Context, id int64) (bool, error) {
	if err := s.ensureOpen(); err != nil {
		return false, err
	}
	if id <= 0 {
		return false, fmt.Errorf("拦截记录 ID 必须大于 0")
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM blocked_logs WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("删除拦截记录失败: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("读取删除结果失败: %w", err)
	}
	return count > 0, nil
}

// Clear 清空全部拦截记录并返回删除数量。
func (s *BlockedStore) Clear(ctx context.Context) (int64, error) {
	if err := s.ensureOpen(); err != nil {
		return 0, err
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM blocked_logs`)
	if err != nil {
		return 0, fmt.Errorf("清空拦截记录失败: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取清空结果失败: %w", err)
	}
	return count, nil
}

// Purge 保留 90 天内、最近命中的 10 万条审计记录。
func (s *BlockedStore) Purge(ctx context.Context) error {
	if err := s.ensureOpen(); err != nil {
		return err
	}
	cutoff := time.Now().UTC().Add(-90 * 24 * time.Hour).Format(blockedLogTimeLayout)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM blocked_logs WHERE timestamp < ?`, cutoff); err != nil {
		return fmt.Errorf("清理内容安全审计历史失败: %w", err)
	}
	return nil
}

// Close 幂等关闭数据库连接。
func (s *BlockedStore) Close() error {
	if s == nil {
		return nil
	}
	return s.close()
}

func (s *BlockedStore) ensureOpen() error {
	if s == nil || !s.isOpen() {
		return ErrBlockedStoreClosed
	}
	return nil
}
