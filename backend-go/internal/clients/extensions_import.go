package clients

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/clients/skills"
	"io"
	"io/fs"
	"slices"
	"strings"
)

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
