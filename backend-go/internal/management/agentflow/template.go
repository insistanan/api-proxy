package agentflow

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	MaxBundleBytes   = 48 << 20
	maxTemplateBytes = 8 << 20
	sharePrefix      = "APXF1."
)

type template struct {
	Format  string    `json:"format"`
	Version int       `json:"version"`
	Graph   FlowInput `json:"graph"`
}

// ExportTemplate 不导出会话、执行记录或用户路径。只有明确选择 ZIP 才打包图片。
func (s *Store) ExportTemplate(graph FlowInput, format string) ([]byte, error) {
	graph.Nodes = append([]FlowNode(nil), graph.Nodes...)
	graph.Edges = append([]FlowEdge(nil), graph.Edges...)
	if err := graph.validate(); err != nil {
		return nil, err
	}
	ids := make(map[string]bool)
	for i := range graph.Nodes {
		n := &graph.Nodes[i]
		n.WorkspacePath, n.Paths = "", nil
		if n.Kind == NodeKindWorkspace {
			n.WorkspacePath = "{{工作区-" + n.ID + "}}"
		}
		if format != "zip" {
			n.Images = nil
		}
		for _, id := range n.Images {
			ids[id] = true
		}
	}
	data, err := json.Marshal(template{"api-proxy.agent-flow", 1, graph})
	if err != nil {
		return nil, err
	}
	if len(data) > maxTemplateBytes || len(ids) > 64 {
		return nil, fmt.Errorf("%w: 模板或附件数量超出限制", ErrInvalid)
	}
	var buffer bytes.Buffer
	switch format {
	case "json":
		return data, nil
	case "code":
		writer := gzip.NewWriter(&buffer)
		_, err = writer.Write(data)
		if err = errors.Join(err, writer.Close()); err != nil {
			return nil, err
		}
		return []byte(sharePrefix + base64.RawURLEncoding.EncodeToString(buffer.Bytes())), nil
	case "zip":
		writer := zip.NewWriter(&buffer)
		size := len(data)
		if err := addFile(writer, "flow.json", data); err != nil {
			return nil, err
		}
		for id := range ids {
			image, err := s.Image(id)
			if err != nil {
				return nil, err
			}
			size += len(image)
			if size > MaxBundleBytes-65536 {
				return nil, fmt.Errorf("%w: 模板包不能超过 48 MiB", ErrInvalid)
			}
			if err := addFile(writer, "assets/"+id, image); err != nil {
				return nil, err
			}
		}
		if err := writer.Close(); err != nil {
			return nil, err
		}
		return buffer.Bytes(), nil
	default:
		return nil, ErrInvalid
	}
}

func addFile(writer *zip.Writer, name string, data []byte) error {
	file, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return err
}

// ImportTemplate 只解析定义，确认后才写入图片；导入不会保存画布或启动任务。
func (s *Store) ImportTemplate(raw []byte, confirm bool) (FlowInput, error) {
	var empty FlowInput
	if len(raw) > MaxBundleBytes {
		return empty, fmt.Errorf("%w: 模板包不能超过 48 MiB", ErrInvalid)
	}
	images := make(map[string][]byte)
	var err error
	switch {
	case bytes.HasPrefix(raw, []byte(sharePrefix)):
		if len(raw) > 2*maxTemplateBytes {
			return empty, ErrInvalid
		}
		compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(raw[len(sharePrefix):])))
		if err != nil {
			return empty, ErrInvalid
		}
		reader, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return empty, ErrInvalid
		}
		raw, err = readLimited(reader, maxTemplateBytes)
		if err != nil {
			return empty, err
		}
	case bytes.HasPrefix(raw, []byte("PK")):
		raw, err = unpack(raw, images)
		if err != nil {
			return empty, err
		}
	}
	var pkg template
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > maxTemplateBytes || !json.Valid(raw) || decoder.Decode(&pkg) != nil || pkg.Format != "api-proxy.agent-flow" || pkg.Version != 1 {
		return empty, fmt.Errorf("%w: 无法识别模板格式或版本", ErrInvalid)
	}
	if err := pkg.Graph.validate(); err != nil {
		return empty, err
	}
	used := make(map[string]bool)
	for i := range pkg.Graph.Nodes {
		n := &pkg.Graph.Nodes[i]
		n.WorkspacePath, n.Paths = "", nil
		if n.Kind == NodeKindWorkspace {
			n.WorkspacePath = "{{工作区-" + n.ID + "}}"
		}
		for _, id := range n.Images {
			if images[id] == nil {
				return empty, fmt.Errorf("%w: 模板缺少图片", ErrInvalid)
			}
			used[id] = true
		}
	}
	if len(used) != len(images) {
		return empty, ErrInvalid
	}
	if confirm {
		for _, data := range images {
			if _, err := s.PutImage(data); err != nil {
				return empty, err
			}
		}
	}
	return pkg.Graph, nil
}

func readLimited(reader io.ReadCloser, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if errors.Join(err, reader.Close()) != nil || len(data) > limit {
		return nil, fmt.Errorf("%w: 分享内容已损坏或超过大小限制", ErrInvalid)
	}
	return data, nil
}

func unpack(raw []byte, images map[string][]byte) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(archive.File) > 65 {
		return nil, ErrInvalid
	}
	var graph []byte
	remaining := MaxBundleBytes
	for _, f := range archive.File {
		id, asset := strings.CutPrefix(f.Name, "assets/")
		isGraph := f.Name == "flow.json" && graph == nil
		isImage := asset && imageID.MatchString(id) && images[id] == nil
		if !f.Mode().IsRegular() || (!isGraph && !isImage) {
			return nil, ErrInvalid
		}
		r, err := f.Open()
		if err != nil {
			return nil, ErrInvalid
		}
		data, err := readLimited(r, min(remaining, MaxImageBytes))
		if err != nil {
			return nil, err
		}
		remaining -= len(data)
		if !asset {
			graph = data
		} else if actual, err := inspectImage(data); err != nil || actual != id {
			return nil, ErrInvalid
		} else {
			images[id] = data
		}
	}
	return graph, nil
}
