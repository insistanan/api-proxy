package memo

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var (
	ErrInvalid  = errors.New("备忘录输入无效")
	ErrNotFound = errors.New("备忘录或附件不存在")
	ErrConflict = errors.New("备忘录已被修改，请重新加载后再保存")
)

const MaxFileSize int64 = 100 << 20
const MaxFiles = 20

type Input struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Content  string `json:"content"`
	Status   string `json:"status"`
}

type Attachment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	MediaType string `json:"mediaType"`
	SHA256    string `json:"sha256"`
}

type Entry struct {
	Input
	ID          string       `json:"id"`
	Attachments []Attachment `json:"attachments"`
	CreatedAt   int64        `json:"createdAt"`
	UpdatedAt   int64        `json:"updatedAt"`
	Revision    string       `json:"revision,omitempty"`
}

type Edit struct {
	Input
	Revision        string   `json:"revision"`
	KeepAttachments []string `json:"keepAttachments"`
}

func normalize(input Input, attachments int) (Input, error) {
	if input.Kind != "text" && input.Kind != "todo" {
		return Input{}, fmt.Errorf("%w：卡片类型无效", ErrInvalid)
	}
	if len(input.Content) > 2<<20 {
		return Input{}, fmt.Errorf("%w：内容不能超过 2 MiB", ErrInvalid)
	}
	if attachments > MaxFiles {
		return Input{}, fmt.Errorf("%w：每张卡片最多 %d 个附件", ErrInvalid, MaxFiles)
	}
	input.Title = strings.TrimSpace(input.Title)
	input.Category = strings.TrimSpace(input.Category)
	if input.Kind == "text" {
		input.Title, input.Category, input.Status = "", "", ""
		if strings.TrimSpace(input.Content) == "" && attachments == 0 {
			return Input{}, fmt.Errorf("%w：请填写内容或添加附件", ErrInvalid)
		}
		return input, nil
	}
	if strings.TrimSpace(input.Content) == "" {
		return Input{}, fmt.Errorf("%w：待办具体内容不能为空", ErrInvalid)
	}
	if utf8.RuneCountInString(input.Title) > 200 || utf8.RuneCountInString(input.Category) > 80 {
		return Input{}, fmt.Errorf("%w：标题最多 200 字，分类最多 80 字", ErrInvalid)
	}
	if input.Status == "" {
		input.Status = "pending"
	}
	switch input.Status {
	case "pending", "in_progress", "completed", "cancelled":
	default:
		return Input{}, fmt.Errorf("%w：待办状态无效", ErrInvalid)
	}
	return input, nil
}
