package clients

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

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

type ImportEntry struct {
	ID       string   `json:"id"`
	Conflict bool     `json:"conflict"`
	Targets  []string `json:"targets,omitempty"`
	Status   string   `json:"status,omitempty"`
}
type ImportPreview struct {
	Revision string        `json:"revision"`
	Entries  []ImportEntry `json:"entries"`
}

func readPackage(raw []byte) (bundle, []mcpsync.Server, error) {
	var idx bundle
	if len(raw) > ExtensionLimit+1<<20 {
		return idx, nil, errors.New("备份过大")
	}
	if !bytes.HasPrefix(raw, []byte("PK")) {
		servers, err := readMCP(raw)
		return idx, servers, err
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return idx, nil, err
	}
	if len(zr.File) > 2048 {
		return idx, nil, errors.New("文件数量超过 2048")
	}
	files := map[string][]byte{}
	modes := map[string]fs.FileMode{}
	seen := map[string]bool{}
	left := uint64(ExtensionLimit)
	for _, f := range zr.File {
		key := strings.ToLower(f.Name)
		if seen[key] || !skills.Shareable(f.Name) || !f.Mode().IsRegular() || f.UncompressedSize64 > left || f.UncompressedSize64 > skills.MaxImportBytes {
			return idx, nil, errors.New("不支持的备份路径、类型或大小")
		}
		seen[key] = true
		left -= f.UncompressedSize64
		rc, err := f.Open()
		if err != nil {
			return idx, nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, int64(f.UncompressedSize64)+1))
		if err = errors.Join(readErr, rc.Close()); err != nil {
			return idx, nil, err
		}
		if uint64(len(data)) != f.UncompressedSize64 {
			return idx, nil, errors.New("文件大小不匹配")
		}
		files[f.Name] = data
		modes[f.Name] = 0600 | f.Mode().Perm()&0111
	}
	if err = json.Unmarshal(files["manifest.json"], &idx); err != nil || idx.Version != 1 || len(idx.Skills) == 0 || len(idx.Skills) > len(files) {
		return idx, nil, errors.New("备份清单缺失或版本不支持")
	}
	delete(files, "manifest.json")
	var servers []mcpsync.Server
	if len(idx.MCP) > 0 {
		servers, err = readMCP(files["mcp.json"])
		if err != nil {
			return idx, nil, err
		}
		if len(idx.MCP) != len(servers) {
			return idx, nil, errors.New("MCP 清单数量不一致")
		}
		for _, server := range servers {
			if !slices.Contains(idx.MCP, server.Name) {
				return idx, nil, errors.New("MCP 清单名称不一致")
			}
		}
		delete(files, "mcp.json")
	}
	for i := range idx.Skills {
		pkg := &idx.Skills[i]
		if !skills.ValidName(pkg.Name) {
			return idx, nil, errors.New("备份技能名称无效")
		}
		pkg.Files = map[string][]byte{}
		pkg.Modes = map[string]fs.FileMode{}
		prefix := "skills/" + pkg.Name + "/"
		for k, b := range files {
			if path, ok := strings.CutPrefix(k, prefix); ok {
				if !skills.Shareable(path) {
					return idx, nil, errors.New("备份文件路径无效")
				}
				pkg.Files[path] = b
				pkg.Modes[path] = modes[k]
				delete(files, k)
			}
		}
		name, _, err := skills.ParseFrontmatter(pkg.Files["SKILL.md"])
		if err != nil || name != pkg.Name {
			return idx, nil, fmt.Errorf("%s 的 SKILL.md 与清单不一致", pkg.Name)
		}
	}
	if len(files) > 0 {
		return idx, nil, errors.New("备份中含未登记的文件")
	}
	return idx, servers, nil
}

func readMCP(raw []byte) ([]mcpsync.Server, error) {
	var doc mcpFile
	if len(raw) > skills.MaxImportBytes || json.Unmarshal(raw, &doc) != nil || doc.Version != 1 || len(doc.Servers) == 0 {
		return nil, errors.New("MCP 文件无效或版本不支持")
	}
	return doc.Servers, mcpsync.ValidateServers(doc.Servers)
}

func (s *SkillsAPI) ImportExtensions(m *mcpsync.Service, raw []byte, revision string, apply []string) (ImportPreview, error) {
	idx, incoming, err := readPackage(raw)
	if err != nil {
		return ImportPreview{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result ImportPreview
	opts, err := s.locationOptions()
	if err != nil {
		return result, err
	}
	versions := map[string]string{}
	for _, pkg := range idx.Skills {
		v, err := skills.ProjectRevision(opts.ProjectDir, pkg.Name)
		if err != nil {
			return result, err
		}
		versions[pkg.Name] = v
		result.Entries = append(result.Entries, ImportEntry{ID: "skill:" + pkg.Name, Conflict: v != "", Targets: pkg.Enabled})
	}
	var servers []mcpsync.Server
	var rev string
	if len(incoming) > 0 {
		servers, rev, err = m.Snapshot()
		if err != nil {
			return result, err
		}
	}
	for _, srv := range incoming {
		e := ImportEntry{ID: "mcp:" + srv.Name, Conflict: slices.ContainsFunc(servers, func(orig mcpsync.Server) bool { return orig.Name == srv.Name })}
		for _, agent := range srv.Agents {
			e.Targets = append(e.Targets, string(agent))
		}
		result.Entries = append(result.Entries, e)
	}
	result.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(sha256.Sum256(raw), opts.ProjectDir, versions, rev))))
	if revision == "" {
		return result, nil
	}
	if result.Revision != revision {
		return result, errors.New("文件或目标已改变，请重新预览")
	}
	var pending []int
	for i := range result.Entries {
		e := &result.Entries[i]
		if !slices.Contains(apply, e.ID) {
			e.Status = "已跳过"
			continue
		}
		if i < len(idx.Skills) {
			pkg := idx.Skills[i]
			e.Status = "已导入"
			if err := skills.RestoreProject(opts, pkg, versions[pkg.Name]); err != nil {
				e.Status = "导入失败：" + err.Error()
			}
			continue
		}
		srv := incoming[i-len(idx.Skills)]
		pos := slices.IndexFunc(servers, func(orig mcpsync.Server) bool { return orig.Name == srv.Name })
		if pos >= 0 {
			servers[pos] = srv
		} else {
			servers = append(servers, srv)
		}
		pending = append(pending, i)
	}
	if len(pending) > 0 {
		err = m.Restore(rev, servers)
		for _, i := range pending {
			result.Entries[i].Status = "已导入"
			if err != nil {
				result.Entries[i].Status = "导入失败：" + err.Error()
			}
		}
	}
	return result, nil
}
