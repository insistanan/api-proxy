package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// fileURI 将磁盘路径转换为 SQLite 的 file URI，保留文件名中的空格、# 和盘符。
func fileURI(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("解析数据库路径失败: %w", err)
	}
	absolute = filepath.ToSlash(absolute)
	if !strings.HasPrefix(absolute, "/") {
		absolute = "/" + absolute
	}
	return (&url.URL{Scheme: "file", Path: absolute}).String(), nil
}

// OpenReadPool 必须在写连接完成建表后调用。独立内存连接会看到另一份空库。
func OpenReadPool(path string, writer *sql.DB) (*sql.DB, error) {
	if path == ":memory:" {
		if writer == nil {
			return nil, errors.New("内存数据库缺少写连接")
		}
		return writer, nil
	}
	uri, err := fileURI(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=cache_size(-512)&_pragma=temp_store(MEMORY)")
	if err != nil {
		return nil, fmt.Errorf("打开只读数据库失败: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("连接只读数据库失败: %w", err), db.Close())
	}
	return db, nil
}

// ClosePools 在后台写入排空后关闭读写连接，内存库只关闭一次。
func ClosePools(writer, reader *sql.DB) error {
	var err error
	if reader != nil && reader != writer {
		err = reader.Close()
	}
	if writer != nil {
		err = errors.Join(err, writer.Close())
	}
	return err
}
