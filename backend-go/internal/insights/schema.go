package insights

// 表定义同时用于新库建表与旧库补列，避免两套字段清单逐渐分叉。
// 主键只能在建表时建立；缺失主键的旧表视为结构损坏，不自动重建。
type tableSchema struct {
	name       string
	columns    []string
	primaryKey []string // 为空表示主键由 columns 内联定义（chat_messages.id）
}

const schemaVersion = 1

var tables = []tableSchema{
	{"meta", []string{
		`key TEXT NOT NULL`, `value TEXT NOT NULL DEFAULT ''`,
	}, []string{"key"}},
	{"sessions", []string{
		`session_key TEXT NOT NULL`, `api_type TEXT NOT NULL DEFAULT ''`,
		`conversation_id TEXT NOT NULL DEFAULT ''`, `client_family TEXT NOT NULL DEFAULT ''`,
		`title TEXT NOT NULL DEFAULT ''`, `first_at INTEGER NOT NULL DEFAULT 0`,
		`last_at INTEGER NOT NULL DEFAULT 0`, `request_count INTEGER NOT NULL DEFAULT 0`,
		`user_turns INTEGER NOT NULL DEFAULT 0`, `subagent INTEGER NOT NULL DEFAULT 0`,
		`incomplete INTEGER NOT NULL DEFAULT 0`, `incomplete_reason TEXT NOT NULL DEFAULT ''`,
		`context_resets INTEGER NOT NULL DEFAULT 0`, `top_model TEXT NOT NULL DEFAULT ''`,
		`member_key TEXT NOT NULL DEFAULT ''`, `ended_at INTEGER NOT NULL DEFAULT 0`,
		`last_request_at INTEGER NOT NULL DEFAULT 0`, `last_request_id TEXT NOT NULL DEFAULT ''`,
		`last_message_count INTEGER NOT NULL DEFAULT 0`,
		`local_key TEXT NOT NULL DEFAULT ''`, `local_revision TEXT NOT NULL DEFAULT ''`,
		`models_json TEXT NOT NULL DEFAULT '[]'`,
	}, []string{"session_key"}},
	{"local_revisions", []string{
		`local_key TEXT NOT NULL`, `revision TEXT NOT NULL DEFAULT ''`, `session_key TEXT NOT NULL DEFAULT ''`,
	}, []string{"local_key"}},
	{"session_models", []string{
		`session_key TEXT NOT NULL`, `kind TEXT NOT NULL`, `channel_id TEXT NOT NULL`,
		`resolved_model TEXT NOT NULL`, `requested_model TEXT NOT NULL`,
		`channel_name TEXT NOT NULL DEFAULT ''`, `success INTEGER NOT NULL DEFAULT 0`,
		`failure INTEGER NOT NULL DEFAULT 0`,
	}, []string{"session_key", "kind", "channel_id", "resolved_model", "requested_model"}},
	{"turns", []string{
		`session_key TEXT NOT NULL`, `turn_no INTEGER NOT NULL`,
		`request_id TEXT NOT NULL DEFAULT ''`, `at INTEGER NOT NULL DEFAULT 0`,
		`user_text TEXT NOT NULL DEFAULT ''`, `user_hash TEXT NOT NULL DEFAULT ''`,
		`assistant_text TEXT NOT NULL DEFAULT ''`, `tool_names_json TEXT NOT NULL DEFAULT '[]'`,
		`filtered_json TEXT NOT NULL DEFAULT '[]'`,
		`context_json TEXT NOT NULL DEFAULT '[]'`, `omitted_events INTEGER NOT NULL DEFAULT 0`,
	}, []string{"session_key", "turn_no"}},
	{"review_tasks", []string{
		`task_id TEXT NOT NULL`, `session_key TEXT NOT NULL DEFAULT ''`,
		`trigger TEXT NOT NULL DEFAULT ''`, `model TEXT NOT NULL DEFAULT ''`,
		`status TEXT NOT NULL DEFAULT 'pending'`, `done INTEGER NOT NULL DEFAULT 0`,
		`total INTEGER NOT NULL DEFAULT 0`, `error TEXT NOT NULL DEFAULT ''`, `cancel_requested INTEGER NOT NULL DEFAULT 0`,
		`created_at INTEGER NOT NULL DEFAULT 0`, `updated_at INTEGER NOT NULL DEFAULT 0`,
	}, []string{"task_id"}},
	{"review_reports", []string{
		`session_key TEXT NOT NULL`, `task_id TEXT NOT NULL DEFAULT ''`,
		`model TEXT NOT NULL DEFAULT ''`, `channel_name TEXT NOT NULL DEFAULT ''`,
		`turns_covered INTEGER NOT NULL DEFAULT 0`, `report_json TEXT NOT NULL DEFAULT '{}'`,
		`source_revision TEXT NOT NULL DEFAULT ''`,
		`created_at INTEGER NOT NULL DEFAULT 0`,
	}, []string{"session_key"}},
	{"profile", []string{
		`singleton INTEGER NOT NULL CHECK (singleton = 1)`, `content TEXT NOT NULL DEFAULT ''`,
		`report_count INTEGER NOT NULL DEFAULT 0`, `model TEXT NOT NULL DEFAULT ''`,
		`status TEXT NOT NULL DEFAULT ''`, `error TEXT NOT NULL DEFAULT ''`,
		`updated_at INTEGER NOT NULL DEFAULT 0`,
	}, []string{"singleton"}},
	{"members", []string{
		`routing_protocol TEXT NOT NULL DEFAULT ''`, `routing_pool_id TEXT NOT NULL DEFAULT ''`,
		`routing_channel_id TEXT NOT NULL DEFAULT ''`, `routing_model TEXT NOT NULL DEFAULT ''`,
		`member_key TEXT NOT NULL`, `family TEXT NOT NULL DEFAULT ''`,
		`display_name TEXT NOT NULL DEFAULT ''`, `nickname TEXT NOT NULL DEFAULT ''`,
		`top_model TEXT NOT NULL DEFAULT ''`, `persona TEXT NOT NULL DEFAULT ''`,
		`persona_locked INTEGER NOT NULL DEFAULT 0`, `persona_summary_count INTEGER NOT NULL DEFAULT 0`,
		`persona_updated_at INTEGER NOT NULL DEFAULT 0`, `avatar_media_id TEXT NOT NULL DEFAULT ''`,
		`joined_at INTEGER NOT NULL DEFAULT 0`, `last_spoke_at INTEGER NOT NULL DEFAULT 0`,
		`offline_reason TEXT NOT NULL DEFAULT ''`,
	}, []string{"member_key"}},
	{"summaries", []string{
		`session_key TEXT NOT NULL`, `member_key TEXT NOT NULL DEFAULT ''`,
		`summary_json TEXT NOT NULL DEFAULT '{}'`, `turns_covered INTEGER NOT NULL DEFAULT 0`,
		`model TEXT NOT NULL DEFAULT ''`, `status TEXT NOT NULL DEFAULT ''`,
		`error TEXT NOT NULL DEFAULT ''`, `updated_at INTEGER NOT NULL DEFAULT 0`,
		`source_ended_at INTEGER NOT NULL DEFAULT 0`, `source_revision TEXT NOT NULL DEFAULT ''`,
	}, []string{"session_key"}},
	{"chat_rounds", []string{
		`round_id TEXT NOT NULL`, `trigger TEXT NOT NULL DEFAULT ''`,
		`status TEXT NOT NULL DEFAULT 'pending'`, `calls INTEGER NOT NULL DEFAULT 0`,
		`started_at INTEGER NOT NULL DEFAULT 0`, `finished_at INTEGER NOT NULL DEFAULT 0`,
		`error TEXT NOT NULL DEFAULT ''`,
	}, []string{"round_id"}},
	{"chat_messages", []string{
		`id INTEGER PRIMARY KEY AUTOINCREMENT`, `round_id TEXT NOT NULL DEFAULT ''`,
		`kind TEXT NOT NULL DEFAULT 'text'`, `member_key TEXT NOT NULL DEFAULT ''`,
		`content TEXT NOT NULL DEFAULT ''`, `media_id TEXT NOT NULL DEFAULT ''`,
		`visible_at INTEGER NOT NULL DEFAULT 0`, `created_at INTEGER NOT NULL DEFAULT 0`,
	}, nil},
	{"media", []string{
		`media_id TEXT NOT NULL`, `mime TEXT NOT NULL DEFAULT ''`,
		`bytes INTEGER NOT NULL DEFAULT 0`, `data BLOB NOT NULL DEFAULT X''`,
		`created_at INTEGER NOT NULL DEFAULT 0`,
	}, []string{"media_id"}},
	{"daily_usage", []string{
		`day TEXT NOT NULL`, `chat_calls INTEGER NOT NULL DEFAULT 0`,
		`background_calls INTEGER NOT NULL DEFAULT 0`,
	}, []string{"day"}},
	{"jobs", []string{
		`job_id TEXT NOT NULL`, `kind TEXT NOT NULL DEFAULT ''`, `target TEXT NOT NULL DEFAULT ''`,
		`status TEXT NOT NULL DEFAULT ''`, `error TEXT NOT NULL DEFAULT ''`,
		`attempted_at INTEGER NOT NULL DEFAULT 0`,
	}, []string{"job_id"}},
}

var indexes = []string{
	`CREATE INDEX IF NOT EXISTS insights_sessions_recent ON sessions(subagent, last_at DESC, session_key)`,
	`CREATE INDEX IF NOT EXISTS insights_models_history ON session_models(resolved_model, success DESC)`,
	`CREATE INDEX IF NOT EXISTS insights_review_tasks_status ON review_tasks(status, created_at)`,
	`CREATE INDEX IF NOT EXISTS insights_summaries_member ON summaries(member_key, updated_at)`,
	`CREATE INDEX IF NOT EXISTS insights_chat_messages_visible ON chat_messages(visible_at, id)`,
	`CREATE INDEX IF NOT EXISTS insights_chat_messages_kind ON chat_messages(kind, id)`,
	`CREATE INDEX IF NOT EXISTS insights_jobs_status ON jobs(kind, status, attempted_at, job_id)`,
}
