package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	_ "modernc.org/sqlite"
)

func openDatabase(ctx context.Context, path string) (*sql.DB, error) {
	return openHistoryDB(ctx, path, "mode=ro&_pragma=busy_timeout(1000)")
}

func openHistoryDB(ctx context.Context, path, options string) (*sql.DB, error) {
	filePath := filepath.ToSlash(path)
	if !strings.HasPrefix(filePath, "/") {
		filePath = "/" + filePath
	}
	dsn := (&url.URL{Scheme: "file", Path: filePath, RawQuery: options}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func hasTable(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, table string) (bool, error) {
	var count int
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&count)
	return count > 0, err
}

func sqliteSidecarStamp(path string) string {
	info, err := os.Stat(path + "-wal")
	if err != nil {
		return ":no-wal"
	}
	return ":wal:" + stamp(info)
}

func (s *Service) scanOpenCode(ctx context.Context, root string) ([]Session, []SourceStatus) {
	path := filepath.Join(root, "opencode.db")
	if configured := strings.TrimSpace(os.Getenv("OPENCODE_DB")); configured != "" {
		path = configured
	}
	absolute, err := filepath.Abs(path)
	state := SourceStatus{Agent: "opencode", Path: path, Errors: []string{}}
	if err != nil {
		state.addError(err.Error())
		return nil, []SourceStatus{state}
	}
	path = absolute
	items := []Session{}
	seen := map[string]bool{}
	if info, err := os.Stat(path); err == nil {
		state.Exists = true
		currentStamp := stamp(info) + sqliteSidecarStamp(path)
		if s.openCodeDB.path == path && s.openCodeDB.stamp == currentStamp {
			// 复用已发布摘要，不为数据库缓存再保存一份完整会话集合。
			for _, item := range s.snapshots["opencode"].Sessions {
				if item.Source == path && item.schema != "legacy" {
					items = append(items, item)
					seen[item.ID] = true
				}
			}
		} else {
			db, err := openDatabase(ctx, path)
			if err != nil {
				state.addError(err.Error())
			} else {
				defer db.Close()
				// 两代数据库可同时存在；先读 V2，同 ID 只保留一份。
				for _, table := range []string{"session_v2", "session"} {
					exists, err := hasTable(ctx, db, table)
					if err != nil {
						state.addError(err.Error())
						continue
					}
					if !exists {
						continue
					}
					var hasParent int
					if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name='parent_id'`, table).Scan(&hasParent); err != nil {
						state.addError(err.Error())
						continue
					}
					parent := "0"
					if hasParent > 0 {
						parent = "COALESCE(parent_id,'')<>''"
					}
					rows, err := db.QueryContext(ctx, "SELECT id,COALESCE(title,''),directory,time_updated,"+parent+" FROM "+table+" ORDER BY time_updated DESC")
					if err != nil {
						state.addError(err.Error())
						continue
					}
					for rows.Next() {
						if len(items) >= 50000 {
							state.addError("会话数量超过 50000，请缩小来源")
							break
						}
						item := Session{Agent: "opencode", Source: path, root: filepath.Dir(path), schema: table}
						if err := rows.Scan(&item.ID, &item.Title, &item.Project, &item.Updated, &item.Subagent); err != nil {
							state.addError(err.Error())
							continue
						}
						if seen[item.ID] {
							continue
						}
						seen[item.ID] = true
						item.Key = key("opencode", path, item.ID)
						item.Resume = "opencode -s " + quote(item.ID)
						if item.Title == "" {
							item.Title = item.ID
						}
						items = append(items, item)
					}
					if err := rows.Err(); err != nil {
						state.addError(err.Error())
					}
					rows.Close()
				}
			}
			// 扫描中数据库变化或读取失败时，下一轮必须重新查询。
			if finalInfo, statErr := os.Stat(path); statErr == nil && state.ErrorCount == 0 && ctx.Err() == nil && stamp(finalInfo)+sqliteSidecarStamp(path) == currentStamp {
				s.openCodeDB = openCodeDBCache{path: path, stamp: currentStamp}
			} else {
				s.openCodeDB = openCodeDBCache{}
			}
		}
	} else {
		s.openCodeDB = openCodeDBCache{}
		if !errors.Is(err, os.ErrNotExist) {
			state.addError(err.Error())
		}
	}
	legacyRoot := filepath.Join(root, "storage", "session")
	legacy := SourceStatus{Agent: "opencode", Path: legacyRoot, Errors: []string{}}
	if _, err := os.Stat(legacyRoot); err == nil {
		legacy.Exists = true
		err = filepath.WalkDir(legacyRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(items) >= 50000 {
				return fmt.Errorf("会话数量超过 50000，请缩小来源")
			}
			if walkErr != nil {
				legacy.addError(walkErr.Error())
				return nil
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(path, ".json") {
				return nil
			}
			if err := agentpaths.Within(legacyRoot, path); err != nil {
				legacy.addError(err.Error())
				return nil
			}
			raw, err := readBoundedFile(path)
			if err != nil {
				legacy.addError(err.Error())
				return nil
			}
			if !gjson.ValidBytes(raw) {
				legacy.addError("无效 JSON: " + path)
				return nil
			}
			value := gjson.ParseBytes(raw)
			id := value.Get("id").String()
			if id == "" || seen[id] {
				return nil
			}
			seen[id] = true
			items = append(items, Session{Key: key("opencode", path, id), Agent: "opencode", ID: id, Title: value.Get("title").String(), Project: value.Get("directory").String(), Updated: value.Get("time.updated").Int(), Source: path, root: filepath.Join(root, "storage"), schema: "legacy", Subagent: value.Get("parentID").String() != "", Resume: "opencode -s " + quote(id)})
			return nil
		})
		if err != nil {
			legacy.addError(err.Error())
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		legacy.addError(err.Error())
	}
	return items, []SourceStatus{state, legacy}
}

func readOpenCode(ctx context.Context, item Session) ([]Message, error) {
	if item.schema == "legacy" {
		return readLegacyOpenCode(ctx, item)
	}
	db, err := openDatabase(ctx, item.Source)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer sqlitedb.Rollback(tx, "History")
	messageTable, partTable := "message", "part"
	if item.schema == "session_v2" {
		messageTable, partTable = "session_message", "session_part"
	}
	query := "SELECT id,'',time_created,data FROM " + messageTable + " WHERE session_id=? ORDER BY time_created,id"
	if item.schema == "session_v2" {
		query = "SELECT id,type,time_created,data FROM session_message WHERE session_id=? ORDER BY seq,rowid"
	}
	rows, err := tx.QueryContext(ctx, query, item.ID)
	if err != nil {
		return nil, err
	}
	type record struct {
		id, role, raw string
		time          int64
	}
	records := []record{}
	bytesRead := 0
	for rows.Next() {
		var entry record
		if err := rows.Scan(&entry.id, &entry.role, &entry.time, &entry.raw); err != nil {
			rows.Close()
			return nil, err
		}
		bytesRead += len(entry.raw)
		if bytesRead > maxSourceBytes {
			rows.Close()
			return nil, ErrSessionTooLarge
		}
		if len(records) >= 200000 {
			rows.Close()
			return nil, fmt.Errorf("OpenCode 会话超过读取上限")
		}
		records = append(records, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	parts := map[string][]gjson.Result{}
	exists, err := hasTable(ctx, tx, partTable)
	if err != nil {
		return nil, err
	}
	if exists {
		partQuery := "SELECT message_id,'',data FROM part WHERE session_id=? ORDER BY time_created,id"
		if partTable == "session_part" {
			partQuery = "SELECT message_id,type,data FROM session_part WHERE session_id=? ORDER BY message_id,ordinal"
		}
		partRows, err := tx.QueryContext(ctx, partQuery, item.ID)
		if err != nil {
			return nil, err
		}
		for partRows.Next() {
			var id, kind, raw string
			if err := partRows.Scan(&id, &kind, &raw); err != nil {
				partRows.Close()
				return nil, err
			}
			bytesRead += len(raw)
			if bytesRead > maxSourceBytes {
				partRows.Close()
				return nil, ErrSessionTooLarge
			}
			if !gjson.Valid(raw) {
				partRows.Close()
				return nil, fmt.Errorf("OpenCode 内容块不是有效 JSON")
			}
			if kind != "" && !gjson.Get(raw, "type").Exists() {
				raw, err = sjson.Set(raw, "type", kind)
				if err != nil {
					partRows.Close()
					return nil, err
				}
			}
			parts[id] = append(parts[id], gjson.Parse(raw))
		}
		if err := partRows.Err(); err != nil {
			partRows.Close()
			return nil, err
		}
		partRows.Close()
	}
	messages := []Message{}
	for _, record := range records {
		if !gjson.Valid(record.raw) {
			return nil, fmt.Errorf("OpenCode 消息不是有效 JSON: %s", record.id)
		}
		message := openCodeMessage(record.id, gjson.Parse(record.raw), parts[record.id])
		if record.role != "" {
			message.Role = record.role
		}
		if message.Time == 0 {
			message.Time = record.time
		}
		if len(message.Blocks) > 0 {
			messages = append(messages, message)
		}
	}
	return messages, nil
}

func openCodeMessage(id string, data gjson.Result, parts []gjson.Result) Message {
	role := data.Get("role").String()
	if role == "" {
		role = data.Get("type").String()
	}
	message := Message{ID: id, Role: role, Time: timestamp(data.Get("time.created")), Model: first(data, "modelID", "model.modelID"), Blocks: []Block{}}
	if text := data.Get("text").String(); text != "" {
		message.Blocks = append(message.Blocks, Block{Kind: "text", Text: text})
	}
	parts = append(parts, data.Get("content").Array()...)
	for _, part := range parts {
		switch part.Get("type").String() {
		case "text":
			message.Blocks = append(message.Blocks, Block{Kind: "text", Text: part.Get("text").String()})
		case "reasoning":
			message.Blocks = append(message.Blocks, Block{Kind: "thinking", Text: part.Get("text").String()})
		case "tool":
			message.Blocks = append(message.Blocks, Block{Kind: "tool_call", Name: part.Get("tool").String(), CallID: part.Get("callID").String(), Text: part.Get("state.input").String()})
			if output := first(part, "state.output", "state.error"); output != "" {
				message.Blocks = append(message.Blocks, Block{Kind: "tool_result", CallID: part.Get("callID").String(), Text: output, Error: part.Get("state.status").String() == "error"})
			}
		case "file":
			if strings.HasPrefix(part.Get("mime").String(), "image/") {
				message.Blocks = append(message.Blocks, Block{Kind: "image", MediaType: part.Get("mime").String(), Text: part.Get("url").String()})
			}
		default:
			message.Blocks = append(message.Blocks, Block{Kind: "notice", Text: "记录类型: " + part.Get("type").String()})
		}
	}
	if tokens := data.Get("tokens"); tokens.IsObject() {
		message.Usage = map[string]float64{}
		for _, field := range []string{"input", "output"} {
			if value := tokens.Get(field); value.Type == gjson.Number {
				message.Usage[field] = value.Float()
			}
		}
	}
	if cost := data.Get("cost"); cost.Type == gjson.Number {
		if message.Usage == nil {
			message.Usage = map[string]float64{}
		}
		message.Usage["cost"] = cost.Float()
	}
	return message
}

func readLegacyOpenCode(ctx context.Context, item Session) ([]Message, error) {
	messageDir := filepath.Join(item.root, "message", item.ID)
	if err := agentpaths.Within(item.root, messageDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(messageDir)
	if err != nil {
		return nil, err
	}
	messages := []Message{}
	bytesRead := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(messageDir, entry.Name())
		if err := agentpaths.Within(item.root, path); err != nil {
			return nil, err
		}
		raw, err := readBoundedFile(path)
		if err != nil {
			return nil, err
		}
		if !gjson.ValidBytes(raw) {
			return nil, fmt.Errorf("OpenCode 消息不是有效 JSON")
		}
		bytesRead += len(raw)
		if bytesRead > maxSourceBytes {
			return nil, ErrSessionTooLarge
		}
		if len(messages) >= 200000 {
			return nil, fmt.Errorf("OpenCode 会话超过读取上限")
		}
		data := gjson.ParseBytes(raw)
		id := data.Get("id").String()
		partDir := filepath.Join(item.root, "part", id)
		if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, "/\\") {
			return nil, fmt.Errorf("OpenCode 消息 ID 无效")
		}
		partEntries, err := os.ReadDir(partDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		parts := []gjson.Result{}
		for _, partEntry := range partEntries {
			if partEntry.IsDir() || !strings.HasSuffix(partEntry.Name(), ".json") {
				continue
			}
			partPath := filepath.Join(partDir, partEntry.Name())
			if err := agentpaths.Within(item.root, partPath); err != nil {
				return nil, err
			}
			partRaw, err := readBoundedFile(partPath)
			if err != nil {
				return nil, err
			}
			if !gjson.ValidBytes(partRaw) {
				return nil, fmt.Errorf("OpenCode 内容块不是有效 JSON")
			}
			parts = append(parts, gjson.ParseBytes(partRaw))
			bytesRead += len(partRaw)
			if bytesRead > maxSourceBytes {
				return nil, ErrSessionTooLarge
			}
		}
		messages = append(messages, openCodeMessage(id, data, parts))
	}
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].Time < messages[j].Time })
	return messages, nil
}
