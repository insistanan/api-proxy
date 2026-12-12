package memo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Upload struct {
	Name string
	Open func() (io.ReadCloser, error)
}

var fileTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".bmp": "image/bmp", ".ico": "image/x-icon",
	".md": "text/markdown", ".doc": "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt": "application/vnd.ms-powerpoint", ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".mp3": "audio/mpeg", ".mp4": "video/mp4", ".html": "text/html", ".htm": "text/html",
}

func attachmentPath(id string, attachment Attachment) string {
	return filepath.Join(id, "attachments", attachment.ID+strings.ToLower(filepath.Ext(attachment.Name)))
}

func (s *Store) writeUpload(ctx context.Context, id string, upload Upload) (result Attachment, _ string, resultErr error) {
	name := filepath.Base(strings.ReplaceAll(upload.Name, "\\", "/"))
	mediaType, ok := fileTypes[strings.ToLower(filepath.Ext(name))]
	if !ok || len(name) > 240 || strings.ContainsAny(name, "\x00\r\n") {
		return Attachment{}, "", fmt.Errorf("%w：不支持的附件类型或文件名", ErrInvalid)
	}
	attachment := Attachment{ID: newID(), Name: name, MediaType: mediaType}
	path := attachmentPath(id, attachment)
	if err := s.root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return Attachment{}, "", err
	}
	source, err := upload.Open()
	if err != nil {
		return Attachment{}, "", err
	}
	defer func() {
		resultErr = errors.Join(resultErr, source.Close())
		if resultErr != nil {
			result = Attachment{}
		}
	}()
	target, err := s.root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Attachment{}, "", err
	}
	defer func() { resultErr = errors.Join(resultErr, target.Close()) }()
	hash := sha256.New()
	writer := io.MultiWriter(target, hash)
	buffer := make([]byte, 64<<10)
	var first []byte
	for {
		if err := ctx.Err(); err != nil {
			return Attachment{}, path, err
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			if first == nil {
				first = append([]byte(nil), buffer[:min(n, 512)]...)
			}
			attachment.Size += int64(n)
			if attachment.Size > MaxFileSize {
				return Attachment{}, path, fmt.Errorf("%w：单个附件不能超过 100 MiB", ErrInvalid)
			}
			if _, err := writer.Write(buffer[:n]); err != nil {
				return Attachment{}, path, err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return Attachment{}, path, readErr
		}
	}
	if strings.HasPrefix(mediaType, "image/") && http.DetectContentType(first) != mediaType {
		return Attachment{}, path, fmt.Errorf("%w：图片内容与扩展名不匹配", ErrInvalid)
	}
	if err := target.Sync(); err != nil {
		return Attachment{}, path, err
	}
	attachment.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return attachment, path, nil
}

func (s *Store) Attachment(ctx context.Context, id, attachmentID string) (*os.File, Attachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, err := scanEntry(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM memos WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		return nil, Attachment{}, err
	}
	index := slices.IndexFunc(entry.Attachments, func(a Attachment) bool { return a.ID == attachmentID })
	if index < 0 {
		return nil, Attachment{}, ErrNotFound
	}
	attachment := entry.Attachments[index]
	if !validID(id) || !validID(attachment.ID) {
		return nil, Attachment{}, fmt.Errorf("附件索引无效")
	}
	file, err := s.root.Open(attachmentPath(id, attachment))
	if errors.Is(err, os.ErrNotExist) {
		return nil, Attachment{}, ErrNotFound
	}
	return file, attachment, err
}

func (s *Store) OpenAttachment(ctx context.Context, id, attachmentID string) error {
	file, attachment, err := s.Attachment(ctx, id, attachmentID)
	if err != nil {
		return err
	}
	defer file.Close()
	path := filepath.Join(s.dir, attachmentPath(id, attachment))
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return fmt.Errorf("附件路径超出备忘录目录")
	}
	return openDefault(resolved)
}
