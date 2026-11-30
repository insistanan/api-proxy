package clients

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	pathpkg "path"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/clients/skills"
)

type skillUpdate struct {
	Name          string            `json:"name"`
	Repository    string            `json:"repository"`
	Installed     string            `json:"installed"`
	Latest        string            `json:"latest,omitempty"`
	UpstreamURL   string            `json:"upstreamUrl,omitempty"`
	Status        string            `json:"status"`
	LocalModified bool              `json:"localModified"`
	Revision      string            `json:"revision,omitempty"`
	Changes       []skillFileChange `json:"changes,omitempty"`
	LocalChanges  []skillFileChange `json:"localChanges,omitempty"`
	Error         string            `json:"error,omitempty"`
}

type skillFileChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type skillUpdateRepository struct {
	commit string
	tree   []githubTreeEntry
	err    error
}

func remoteSkillVersions(tree []githubTreeEntry, skillFile string) ([]remoteSkillFile, map[string]string, error) {
	if !validRemoteRelativePath(skillFile) || !strings.EqualFold(pathpkg.Base(skillFile), "SKILL.md") ||
		!slices.ContainsFunc(tree, func(entry githubTreeEntry) bool { return entry.Type == "blob" && entry.Path == skillFile }) {
		return nil, nil, fmt.Errorf("上游已找不到原 Skill 路径: %s", skillFile)
	}
	files, err := collectRemoteSkillFiles(tree, skillFile, pathpkg.Dir(skillFile))
	if err != nil {
		return nil, nil, err
	}
	if len(files) > maxRemoteSkillFiles {
		return nil, nil, fmt.Errorf("远程 Skill 文件数量超过 %d 个", maxRemoteSkillFiles)
	}
	versions := make(map[string]string, len(files))
	var totalSize int64
	for _, file := range files {
		if file.entry.Mode != "100644" && file.entry.Mode != "100755" {
			return nil, nil, fmt.Errorf("远程 Skill 文件模式不受支持: %s (%s)", file.relative, file.entry.Mode)
		}
		if file.entry.Size < 0 || file.entry.Size > maxRemoteSkillFileBytes || !commitSHAPattern.MatchString(file.entry.SHA) {
			return nil, nil, fmt.Errorf("远程 Skill 文件过大或版本无效: %s", file.relative)
		}
		totalSize += file.entry.Size
		if totalSize > maxRemoteSkillTotalBytes {
			return nil, nil, fmt.Errorf("远程 Skill 总大小超过 %d MB", maxRemoteSkillTotalBytes/(1<<20))
		}
		if _, duplicate := versions[file.relative]; duplicate {
			return nil, nil, fmt.Errorf("远程 Skill 文件路径重复: %s", file.relative)
		}
		versions[file.relative] = file.entry.Mode + ":" + file.entry.SHA
	}
	return files, versions, nil
}

func compareSkillVersions(old, next map[string]string) []skillFileChange {
	var changes []skillFileChange
	for path, version := range next {
		previous, exists := old[path]
		if !exists {
			changes = append(changes, skillFileChange{Path: path, Kind: "added"})
		} else if previous != version {
			changes = append(changes, skillFileChange{Path: path, Kind: "modified"})
		}
	}
	for path := range old {
		if _, exists := next[path]; !exists {
			changes = append(changes, skillFileChange{Path: path, Kind: "deleted"})
		}
	}
	slices.SortFunc(changes, func(a, b skillFileChange) int { return strings.Compare(a.Path, b.Path) })
	return changes
}

func updateRevision(item skills.RemoteInstallation, nextCommit string) string {
	return skills.ContentSHA256([]byte(strings.Join([]string{
		item.Path, item.Revision, item.Source.Repository, item.Source.Path, item.Source.Commit, nextCommit,
	}, "\x00")))
}

func updateRepository(source skills.RemoteSource) (string, string, error) {
	owner, repo, _, err := parseRemoteSkillID(source.Repository + "/" + source.Path)
	if err != nil || owner == "." || owner == ".." || repo == "." || repo == ".." ||
		source.Repository != owner+"/"+repo || !commitSHAPattern.MatchString(source.Commit) || len(source.Files) == 0 {
		return "", "", errors.New("Skill 上游记录无效，请重新安装以关联来源")
	}
	return owner, repo, nil
}

func (s *SkillsAPI) CheckUpdates() gin.HandlerFunc {
	return func(c *gin.Context) {
		var local map[string]skills.RemoteInstallation
		var projectDir string
		err := s.WithLock(func() error {
			opts, err := s.locationOptions()
			if err != nil {
				return err
			}
			projectDir = opts.ProjectDir
			local, err = skills.ProjectRemoteInstallations(projectDir)
			return err
		})
		if err != nil {
			respondClientFileError(c, err)
			return
		}

		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
		defer cancel()
		checked := make(map[string]skillUpdateRepository)
		result := make([]skillUpdate, 0, len(local))
		for _, name := range slices.Sorted(maps.Keys(local)) {
			item := local[name]
			item, err := item.InspectLocal(projectDir, name)
			row := skillUpdate{Name: name, Repository: item.Source.Repository, Installed: item.Source.Commit, Status: "error", LocalModified: item.LocalModified}
			if item.LocalFiles != nil {
				row.LocalChanges = compareSkillVersions(item.Source.LocalFiles, item.LocalFiles)
			}
			if err == nil && item.Source.Repository == "" {
				continue
			}
			if err == nil {
				owner, repo, sourceErr := updateRepository(item.Source)
				if sourceErr != nil {
					row.Error = sourceErr.Error()
					result = append(result, row)
					continue
				}
				key := strings.ToLower(item.Source.Repository)
				head, ok := checked[key]
				if !ok {
					_, head.commit, head.err = fetchRemoteSkillHead(ctx, owner, repo)
					if head.err == nil {
						head.tree, head.err = fetchRemoteSkillTree(ctx, owner, repo, head.commit)
					}
					checked[key] = head
				}
				err = head.err
				if err == nil {
					_, versions, errTree := remoteSkillVersions(head.tree, item.Source.Path)
					err = errTree
					if err == nil {
						row.Latest = head.commit
						row.UpstreamURL = remoteSkillTreeURL("https://github.com/"+item.Source.Repository, head.commit, pathpkg.Dir(item.Source.Path))
						row.Changes = compareSkillVersions(item.Source.Files, versions)
						switch {
						case item.LocalModified:
							row.Status = "local-modified"
						case len(row.Changes) == 0:
							row.Status = "current"
						default:
							row.Status = "available"
							row.Revision = updateRevision(item, head.commit)
						}
					}
				}
			}
			if err != nil {
				row.Error = err.Error()
			}
			result = append(result, row)
		}
		c.JSON(http.StatusOK, gin.H{"updates": result})
	}
}

func (s *SkillsAPI) ApplyUpdate() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Name     string `json:"name"`
			Commit   string `json:"commit"`
			Revision string `json:"revision"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || !skills.ValidName(req.Name) || !commitSHAPattern.MatchString(req.Commit) || req.Revision == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "更新需要有效的 Skill 名称、预览版本和修订号"})
			return
		}
		var item skills.RemoteInstallation
		var opts skills.LocationOptions
		check := func() error {
			var err error
			opts, err = s.locationOptions()
			if err != nil {
				return err
			}
			items, err := skills.ProjectRemoteInstallations(opts.ProjectDir)
			if err != nil {
				return err
			}
			var exists bool
			item, exists = items[req.Name]
			if !exists {
				return fmt.Errorf("%w: Skill 或预览已变化，请重新检查更新", filetxn.ErrConflict)
			}
			item, err = item.InspectLocal(opts.ProjectDir, req.Name)
			if err != nil {
				return err
			}
			if updateRevision(item, req.Commit) != req.Revision {
				return fmt.Errorf("%w: Skill 或预览已变化，请重新检查更新", filetxn.ErrConflict)
			}
			if item.LocalModified {
				return fmt.Errorf("%w: Skill 已被本地修改，请先查看差异", filetxn.ErrConflict)
			}
			return nil
		}
		if err := s.WithLock(check); err != nil {
			respondClientFileError(c, err)
			return
		}
		owner, repo, err := updateRepository(item.Source)
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Minute)
		defer cancel()
		tree, err := fetchRemoteSkillTree(ctx, owner, repo, req.Commit)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		pkg, err := loadRemoteSkillAt(ctx, owner, repo, req.Commit, item.Source.Path, "", githubRepositoryResponse{}, tree)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		if pkg.Name != req.Name || maps.Equal(pkg.Origin.Files, item.Source.Files) {
			c.JSON(http.StatusConflict, gin.H{"error": "上游 Skill 已改名或没有内容更新，请重新检查"})
			return
		}
		var report skills.SyncReport
		err = s.WithLock(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := check(); err != nil {
				return err
			}
			var err error
			report, err = skills.UpdateRemote(opts, pkg.Name, item.Revision, pkg.Files, pkg.Modes, pkg.Origin)
			return err
		})
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"report": report})
	}
}
