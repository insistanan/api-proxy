package promptlibrary

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	MaxImport       = 200
	MaxContentBytes = 64 * 1024
	MaxPackageBytes = 8 * 1024 * 1024
)

var (
	ErrInvalid  = errors.New("提示词无效")
	ErrNotFound = errors.New("提示词不存在")
	ErrConflict = errors.New("提示词已被修改，请刷新后重新编辑")
)

type Input struct {
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Tags    []string `json:"tags"`
	Pinned  bool     `json:"pinned"`
}

type Entry struct {
	Input
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type ImportResult struct {
	Entries []Entry `json:"entries"`
	Added   int     `json:"added"`
	Skipped int     `json:"skipped"`
}

func normalize(input Input) (Input, error) {
	input.Title = strings.TrimSpace(input.Title)
	if input.Title == "" || utf8.RuneCountInString(input.Title) > 200 || strings.ContainsAny(input.Title, "\r\n\x00") {
		return Input{}, fmt.Errorf("%w: 标题须为 1–200 个字符且不能含换行或空字符", ErrInvalid)
	}
	if !utf8.ValidString(input.Content) || strings.TrimSpace(input.Content) == "" || len(input.Content) > MaxContentBytes || strings.ContainsRune(input.Content, 0) {
		return Input{}, fmt.Errorf("%w: 正文不能为空、包含空字符或超过 64 KiB", ErrInvalid)
	}
	if len(input.Tags) > 20 {
		return Input{}, fmt.Errorf("%w: 标签不能超过 20 个", ErrInvalid)
	}
	tags := []string{}
	seen := map[string]bool{}
	for _, raw := range input.Tags {
		tag := strings.TrimSpace(raw)
		if tag == "" || utf8.RuneCountInString(tag) > 40 || strings.ContainsAny(tag, "\r\n\x00") {
			return Input{}, fmt.Errorf("%w: 标签须为 1–40 个字符且不能含换行或空字符", ErrInvalid)
		}
		if !seen[tag] {
			tags = append(tags, tag)
			seen[tag] = true
		}
	}
	input.Tags = tags
	return input, nil
}
