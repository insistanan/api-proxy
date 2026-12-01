package history

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/clients/agentpaths"
)

type savedValue struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
}

type savedTable struct {
	Name    string         `json:"name"`
	Columns []string       `json:"columns"`
	Rows    [][]savedValue `json:"rows"`
	where   string
	args    []any
}

func sqlName(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func openHistoryWriteDB(ctx context.Context, path string) (*sql.DB, error) {
	filePath := filepath.ToSlash(path)
	if !strings.HasPrefix(filePath, "/") {
		filePath = "/" + filePath
	}
	dsn := (&url.URL{Scheme: "file", Path: filePath, RawQuery: "mode=rw&_pragma=busy_timeout(1000)&_pragma=foreign_keys(ON)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func snapshotRevision(tables []savedTable) (string, error) {
	raw, err := json.Marshal(tables)
	if err != nil {
		return "", fmt.Errorf("编码会话备份修订失败: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func snapshotOpenCode(ctx context.Context, item Session) ([]savedTable, error) {
	db, err := openDatabase(ctx, item.Source)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return snapshotSessionRows(ctx, tx, item)
}

func snapshotSessionRows(ctx context.Context, tx *sql.Tx, item Session) ([]savedTable, error) {
	var triggers int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='trigger'").Scan(&triggers); err != nil {
		return nil, err
	}
	if triggers > 0 {
		return nil, fmt.Errorf("OpenCode 数据库存在触发器，无法核实删除的附带影响，请使用原生客户端")
	}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	columns := map[string][]string{}
	for _, name := range names {
		rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+sqlName(name)+")")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var cid, notNull, pk int
			var column, kind string
			var defaultValue any
			if err := rows.Scan(&cid, &column, &kind, &notNull, &defaultValue, &pk); err != nil {
				rows.Close()
				return nil, err
			}
			columns[name] = append(columns[name], column)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	has := func(table, column string) bool {
		for _, candidate := range columns[table] {
			if candidate == column {
				return true
			}
		}
		return false
	}
	found := false
	for _, table := range []string{"session_v2", "session"} {
		if !has(table, "id") {
			continue
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+sqlName(table)+" WHERE id=?", item.ID).Scan(&count); err != nil {
			return nil, err
		}
		found = found || count > 0
		if has(table, "parent_id") {
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+sqlName(table)+" WHERE parent_id=?", item.ID).Scan(&count); err != nil {
				return nil, err
			}
			if count > 0 {
				return nil, fmt.Errorf("OpenCode 会话仍有子会话，请先单独处理子会话，避免级联误删")
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("OpenCode 会话已不存在，请刷新")
	}

	result := []savedTable{}
	bytesRead, count := 0, 0
	for _, name := range names {
		where := ""
		args := []any{}
		switch {
		case name == "session" || name == "session_v2":
			where, args = "id=?", []any{item.ID}
		case has(name, "session_id"):
			where, args = "session_id=?", []any{item.ID}
		case name == "event_sequence" && has(name, "aggregate_id"):
			where, args = "aggregate_id=?", []any{item.ID}
		case has(name, "message_id"):
			parts := []string{}
			for _, messages := range []string{"message", "session_message"} {
				if has(messages, "id") && has(messages, "session_id") {
					parts = append(parts, "message_id IN (SELECT id FROM "+sqlName(messages)+" WHERE session_id=?)")
					args = append(args, item.ID)
				}
			}
			where = strings.Join(parts, " OR ")
		}
		if where == "" {
			continue
		}
		cols := columns[name]
		quoted := make([]string, len(cols))
		for index, column := range cols {
			quoted[index] = sqlName(column)
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+strings.Join(quoted, ",")+" FROM "+sqlName(name)+" WHERE "+where+" ORDER BY "+strings.Join(quoted, ","), args...)
		if err != nil {
			return nil, err
		}
		table := savedTable{Name: name, Columns: cols, Rows: [][]savedValue{}, where: where, args: args}
		for rows.Next() {
			values := make([]any, len(cols))
			dest := make([]any, len(cols))
			for index := range values {
				dest[index] = &values[index]
			}
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return nil, err
			}
			row := make([]savedValue, len(cols))
			for index, value := range values {
				switch value := value.(type) {
				case nil:
					row[index] = savedValue{Kind: "null"}
				case int64:
					row[index] = savedValue{Kind: "int", Value: strconv.FormatInt(value, 10)}
				case float64:
					row[index] = savedValue{Kind: "real", Value: strconv.FormatFloat(value, 'g', -1, 64)}
				case string:
					row[index] = savedValue{Kind: "text", Value: value}
				case []byte:
					row[index] = savedValue{Kind: "blob", Value: base64.StdEncoding.EncodeToString(value)}
				default:
					rows.Close()
					return nil, fmt.Errorf("不支持备份 SQLite 数据类型 %T", value)
				}
				bytesRead += len(row[index].Value)
			}
			count++
			if count > 200000 || bytesRead > maxSourceBytes {
				rows.Close()
				return nil, fmt.Errorf("会话备份超过 64 MiB / 200000 行上限，请在原生客户端处理")
			}
			table.Rows = append(table.Rows, row)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		result = append(result, table)
	}
	if err := checkOpenCodeReferences(ctx, tx, names, result); err != nil {
		return nil, err
	}
	return result, nil
}

// 未纳入备份的依赖可能被 SQLite 级联删除，遇到未知关系时必须拒绝自动操作。
func checkOpenCodeReferences(ctx context.Context, tx *sql.Tx, names []string, tables []savedTable) error {
	type referenceCheck struct {
		table string
		query string
		args  []any
	}
	checks := []referenceCheck{}
	selected := map[string]savedTable{}
	for _, table := range tables {
		selected[table.Name] = table
	}
	for _, name := range names {
		rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_list("+sqlName(name)+")")
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, seq int
			var parent, from, onUpdate, onDelete, match string
			var to sql.NullString
			if err := rows.Scan(&id, &seq, &parent, &from, &to, &onUpdate, &onDelete, &match); err != nil {
				rows.Close()
				return err
			}
			parentTable, parentSelected := selected[parent]
			childTable, childSelected := selected[name]
			if parentSelected && !childSelected {
				rows.Close()
				return fmt.Errorf("OpenCode 表 %s 含未核实的会话依赖，拒绝自动删除", name)
			}
			// CASCADE 之外的动作可能修改保留记录，不能仅靠行备份恢复。
			if parentSelected && (strings.EqualFold(onDelete, "SET NULL") || strings.EqualFold(onDelete, "SET DEFAULT")) {
				rows.Close()
				return fmt.Errorf("OpenCode 表 %s 存在会修改其他记录的删除关系，请使用原生客户端", name)
			}
			if !parentSelected {
				continue
			}
			if seq > 0 || !to.Valid || to.String == "" {
				rows.Close()
				return fmt.Errorf("OpenCode 表 %s 存在未核实的复合或隐式外键，请使用原生客户端", name)
			}
			// 先收集待检查语句，关闭 PRAGMA 游标后再查询，兼容单连接驱动。
			query := "SELECT count(*) FROM " + sqlName(name) + " WHERE " + sqlName(from) +
				" IN (SELECT " + sqlName(to.String) + " FROM " + sqlName(parent) + " WHERE " + parentTable.where + ")" +
				" AND NOT COALESCE((" + childTable.where + "),0)"
			args := append(append([]any{}, parentTable.args...), childTable.args...)
			checks = append(checks, referenceCheck{table: name, query: query, args: args})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	for _, check := range checks {
		var count int
		if err := tx.QueryRowContext(ctx, check.query, check.args...).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("OpenCode 表 %s 存在跨会话依赖，拒绝影响备份范围之外的记录", check.table)
		}
	}
	return nil
}

func tablePhase(name string) int {
	switch name {
	case "session", "session_v2":
		return 2
	case "message", "session_message":
		return 1
	default:
		return 0
	}
}

func deleteOpenCode(ctx context.Context, item Session, revision string, receipt *deleteReceipt) error {
	if err := agentpaths.Within(item.root, item.Source); err != nil {
		return err
	}
	db, err := openHistoryWriteDB(ctx, item.Source)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); err != nil {
		return err
	}
	tables, err := snapshotSessionRows(ctx, tx, item)
	if err != nil {
		return err
	}
	current, err := snapshotRevision(tables)
	if err != nil {
		return err
	}
	if current != revision {
		return fmt.Errorf("OpenCode 会话已变化，请停止原生会话并重新预览")
	}
	receipt.Tables = tables
	if err := writeReceipt(receipt); err != nil {
		return fmt.Errorf("写入恢复备份失败: %w", err)
	}
	// 先删内容，再删消息和会话；事务内延迟核对外键。
	for _, phase := range []int{0, 1, 2} {
		for _, table := range tables {
			if tablePhase(table.Name) != phase {
				continue
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+sqlName(table.Name)+" WHERE "+table.where, table.args...); err != nil {
				return fmt.Errorf("删除 %s 失败，事务将回滚: %w", table.Name, err)
			}
		}
	}
	// 提交结果异常时不能假定尚未生效，交由调用方明确提示核对。
	receipt.committed = true
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("OpenCode 删除事务提交失败: %w", err)
	}
	return nil
}

func restoreOpenCode(ctx context.Context, receipt *deleteReceipt) error {
	if err := agentpaths.Within(receipt.root, receipt.Database); err != nil {
		return err
	}
	db, err := openHistoryWriteDB(ctx, receipt.Database)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); err != nil {
		return err
	}
	var triggers int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='trigger'").Scan(&triggers); err != nil {
		return err
	}
	if triggers > 0 {
		return fmt.Errorf("OpenCode 数据库出现触发器，拒绝自动恢复，请依据备份人工核对")
	}
	// 普通 INSERT 遇到冲突即回滚，绝不替换或合并原生端重新生成的记录。
	for _, table := range receipt.Tables {
		if tablePhase(table.Name) != 2 {
			continue
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+sqlName(table.Name)+" WHERE id=?", receipt.SessionID).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("原生会话已重新出现，拒绝覆盖")
		}
	}
	for _, phase := range []int{2, 1, 0} {
		for _, table := range receipt.Tables {
			if tablePhase(table.Name) != phase {
				continue
			}
			columns := make([]string, len(table.Columns))
			placeholders := make([]string, len(columns))
			for index, column := range table.Columns {
				columns[index], placeholders[index] = sqlName(column), "?"
			}
			query := "INSERT INTO " + sqlName(table.Name) + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
			for _, row := range table.Rows {
				values := make([]any, len(row))
				for index, value := range row {
					switch value.Kind {
					case "null":
						values[index] = nil
					case "text":
						values[index] = value.Value
					case "int":
						values[index], err = strconv.ParseInt(value.Value, 10, 64)
					case "real":
						values[index], err = strconv.ParseFloat(value.Value, 64)
					case "blob":
						values[index], err = base64.StdEncoding.DecodeString(value.Value)
					default:
						return fmt.Errorf("备份值类型无效")
					}
					if err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, query, values...); err != nil {
					return fmt.Errorf("恢复 %s 失败，事务将回滚: %w", table.Name, err)
				}
			}
		}
	}
	receipt.committed = true
	return tx.Commit()
}
