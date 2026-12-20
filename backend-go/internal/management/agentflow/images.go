package agentflow

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

const MaxImageBytes = 10 << 20

var imageID = regexp.MustCompile(`^[a-f0-9]{64}\.(png|jpeg)$`)

func inspectImage(data []byte) (string, error) {
	if len(data) > MaxImageBytes {
		return "", fmt.Errorf("%w: 仅支持不超过 10 MiB 的图片", ErrInvalid)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || int64(cfg.Width)*int64(cfg.Height) > 32_000_000 {
		return "", fmt.Errorf("%w: 请选择不超过 3200 万像素的 PNG 或 JPEG 图片", ErrInvalid)
	}
	return fmt.Sprintf("%x.%s", sha256.Sum256(data), format), nil
}

// 原生首轮已执行。单张预览无法保存时只计入缺图，不触发重发。
func (s *Store) nativePreviews(data [][]byte) ([]string, int) {
	missing := max(0, len(data)-8)
	var ids []string
	seen := make(map[string]bool)
	for _, raw := range data[:min(8, len(data))] {
		id, err := inspectImage(raw)
		if err != nil {
			missing++
			continue
		}
		if seen[id] {
			continue
		}
		if _, err := s.PutImage(raw); err != nil {
			missing++
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, missing
}

// PutImage 按内容寻址，历史运行只引用不可变附件，不覆盖用户的原始文件。
func (s *Store) PutImage(data []byte) (string, error) {
	id, err := inspectImage(data)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.assets, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(s.assets, ".upload-")
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	err = errors.Join(writeErr, file.Close())
	if err == nil {
		// 只发布完整文件，不替换其他画布或运行已引用的原图。登记回滚也只清理临时名。
		dest := filepath.Join(s.assets, id)
		err = os.Link(file.Name(), dest)
		if errors.Is(err, os.ErrExist) {
			info, statErr := os.Lstat(dest)
			switch {
			case statErr != nil:
				err = statErr
			case !info.Mode().IsRegular():
				err = fmt.Errorf("%w: 图片存储路径异常", ErrInvalid)
			default:
				_, err = s.Image(id)
			}
		}
	}
	if err := errors.Join(err, os.Remove(file.Name())); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) Image(id string) ([]byte, error) {
	if !imageID.MatchString(id) {
		return nil, ErrInvalid
	}
	file, err := os.OpenInRoot(s.assets, id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, MaxImageBytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, err
	}
	if actual, err := inspectImage(data); err != nil || actual != id {
		return nil, fmt.Errorf("%w: 图片已损坏，请重新添加", ErrInvalid)
	}
	return data, nil
}

func (s *Store) checkImages(g FlowInput) error {
	for _, node := range g.Nodes {
		for _, id := range node.Images {
			if !imageID.MatchString(id) {
				return ErrInvalid
			}
			if file, err := os.Lstat(filepath.Join(s.assets, id)); err != nil || !file.Mode().IsRegular() {
				return fmt.Errorf("%w: 图片不存在，请重新添加", ErrInvalid)
			}
		}
	}
	return nil
}
