package clients

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/clients/skills"
)

const ExtensionLimit = 64 << 20

type Selection struct {
	Skills []string `json:"skills"`
	MCP    []string `json:"mcp"`
}
type bundle struct {
	Version int               `json:"version"`
	Skills  []skills.Transfer `json:"skills"`
	MCP     []string          `json:"mcp,omitempty"`
}
type mcpFile struct {
	Version int              `json:"version"`
	Servers []mcpsync.Server `json:"servers"`
}

func (s *SkillsAPI) ExtensionInventory(m *mcpsync.Service) (Selection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, err := s.locationOptions()
	if err != nil {
		return Selection{}, err
	}
	entries, err := skills.Scan(skills.Location{Key: "project", Path: opts.ProjectDir}, opts.ProjectDir)
	if err != nil {
		return Selection{}, err
	}
	names := Selection{Skills: []string{}, MCP: []string{}}
	for _, entry := range entries {
		if entry.Valid {
			names.Skills = append(names.Skills, entry.Name)
		}
	}
	servers, _, err := m.Snapshot()
	if err != nil {
		return Selection{}, err
	}
	for _, server := range servers {
		names.MCP = append(names.MCP, server.Name)
	}
	return names, nil
}

func exportMCP(m *mcpsync.Service, names []string) ([]byte, error) {
	servers, _, err := m.Snapshot()
	if err != nil {
		return nil, err
	}
	doc := mcpFile{Version: 1}
	for _, srv := range servers {
		if slices.Contains(names, srv.Name) {
			doc.Servers = append(doc.Servers, srv)
		}
	}
	if len(doc.Servers) != len(names) {
		return nil, errors.New("选中的 MCP 不存在或重复")
	}
	return json.MarshalIndent(doc, "", "  ")
}

type bundleWriter struct {
	zw    *zip.Writer
	size  int64
	count int
}

func (w *bundleWriter) write(name string, mode fs.FileMode, size int64, r io.Reader) error {
	if size > skills.MaxImportBytes || w.size+size > ExtensionLimit || w.count >= 2048 {
		return errors.New("备份超过限制：单文件 20 MiB、总计 64 MiB、最多 2048 个文件")
	}
	w.size += size
	w.count++
	header := zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(mode)
	entry, err := w.zw.CreateHeader(&header)
	if err != nil {
		return err
	}
	n, err := io.Copy(entry, io.LimitReader(r, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return errors.New("文件在导出时发生变化")
	}
	return nil
}

func (w *bundleWriter) writeSkill(root, name string) error {
	dir := filepath.Join(root, name)
	return filepath.WalkDir(dir, func(file string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if file == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !skills.Shareable(rel) {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("无法备份特殊文件 %s", rel)
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		return errors.Join(w.write("skills/"+name+"/"+rel, info.Mode(), info.Size(), f), f.Close())
	})
}

func (s *SkillsAPI) ExportExtensions(m *mcpsync.Service, sel Selection) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(sel.Skills) == 0 && len(sel.MCP) == 0 {
		return nil, errors.New("请至少选择一个项目")
	}
	var buf bytes.Buffer
	w := bundleWriter{zw: zip.NewWriter(&buf)}
	if len(sel.MCP) > 0 {
		data, err := exportMCP(m, sel.MCP)
		if err != nil {
			return nil, err
		}
		if len(data) > skills.MaxImportBytes {
			return nil, errors.New("MCP 文件超过 20 MiB")
		}
		if len(sel.Skills) == 0 {
			return data, nil
		}
		if err = w.write("mcp.json", 0600, int64(len(data)), bytes.NewReader(data)); err != nil {
			return nil, err
		}
	}
	opts, err := s.locationOptions()
	if err != nil {
		return nil, err
	}
	manifest, err := skills.ReadManifest(opts.ProjectDir)
	if err != nil {
		return nil, err
	}
	index := bundle{Version: 1, MCP: sel.MCP}
	for i, name := range sel.Skills {
		if slices.Contains(sel.Skills[:i], name) {
			return nil, errors.New("Skill 重复")
		}
		rev, err := skills.ProjectRevision(opts.ProjectDir, name)
		if err != nil {
			return nil, err
		}
		if rev == "" {
			return nil, fmt.Errorf("找不到 %s", name)
		}
		if err = w.writeSkill(opts.ProjectDir, name); err != nil {
			return nil, err
		}
		now, err := skills.ProjectRevision(opts.ProjectDir, name)
		if err != nil {
			return nil, err
		}
		if now != rev {
			return nil, fmt.Errorf("%s 在导出期间被修改", name)
		}
		index.Skills = append(index.Skills, skills.Transfer{Name: name, Version: rev, Enabled: manifest.Skills[name]})
	}
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = w.write("manifest.json", 0600, int64(len(data)), bytes.NewReader(data)); err != nil {
		return nil, err
	}
	if err = w.zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
