package skills

import (
	"encoding/hex"
	"fmt"
	"io/fs"
	"path/filepath"

	"insistanan/api-proxy/internal/clients/filetxn"
)

// RemoteSource 记录安装时解析出的确切上游路径及各资源的版本。本机副本基线由托管记录保存。
type RemoteSource struct {
	Repository string            `json:"repository"`
	Path       string            `json:"path"`
	Commit     string            `json:"commit"`
	Files      map[string]string `json:"files"`
	LocalFiles map[string]string `json:"localFiles,omitempty"`
}

type RemoteInstallation struct {
	Source        RemoteSource
	Path          string
	Revision      string
	LocalModified bool
	LocalFiles    map[string]string
	previous      *RemoteSource
	before        string
}

func ProjectRemoteInstallations(projectDir string) (map[string]RemoteInstallation, error) {
	state, err := readOwnership(projectDir)
	if err != nil {
		return nil, err
	}
	result := make(map[string]RemoteInstallation)
	for _, entry := range state.Entries {
		if entry.Agent != "project" || (entry.Remote == nil && entry.PreviousRemote == nil) || entry.After == "" {
			continue
		}
		item := RemoteInstallation{Path: entry.Path, Revision: entry.After, previous: entry.PreviousRemote, before: entry.Before}
		if entry.Remote != nil {
			item.Source = *entry.Remote
		}
		result[entry.Name] = item
	}
	return result, nil
}

// InspectLocal 核对当前目录与安装基线，避免把外部编辑当成可更新的原版。
func (item RemoteInstallation) InspectLocal(projectDir, name string) (RemoteInstallation, error) {
	root, err := resolveProjectDir(projectDir)
	if err != nil {
		return item, err
	}
	path := filepath.Join(root, name)
	identity, err := filetxn.Identity(path)
	if err != nil {
		return item, err
	}
	current, hashes, err := directorySnapshot(path)
	if err != nil {
		return item, err
	}
	if current != item.Revision && current == item.before && item.previous != nil {
		item.Source, item.Revision = *item.previous, item.before
	}
	item.LocalModified = current != item.Revision || identity != item.Path
	if item.LocalModified && item.Source.LocalFiles != nil {
		item.LocalFiles = localFileVersions(hashes)
	}
	return item, nil
}

func localFileVersions(hashes map[string][32]byte) map[string]string {
	versions := make(map[string]string, len(hashes))
	for path, hash := range hashes {
		versions[path] = hex.EncodeToString(hash[:])
	}
	return versions
}

// UpdateRemote 先发布项目副本和来源记录，再单独同步已启用的 Agent。
func UpdateRemote(opts LocationOptions, name, expected string, files map[string][]byte, modes map[string]fs.FileMode, remote RemoteSource) (SyncReport, error) {
	if expected == "" || !ValidName(name) {
		return SyncReport{}, filetxn.ErrConflict
	}
	manifest, err := ReadManifest(opts.ProjectDir)
	if err != nil {
		return SyncReport{}, err
	}
	root, err := resolveProjectDir(opts.ProjectDir)
	if err != nil {
		return SyncReport{}, err
	}
	project := Location{Key: "project", Path: root, Agent: "项目 Skills 目录"}
	if err := prepareManagedInstall(opts, []Location{project}, name, "", files, modes, &remote, expected); err != nil {
		return SyncReport{}, err
	}
	state, err := readOwnership(root)
	if err != nil {
		return SyncReport{}, &filetxn.CommitError{Files: []string{filepath.Join(root, name)}, Err: err}
	}
	published := state.Entries["project:"+name]
	if published.Remote == nil || published.Remote.Commit != remote.Commit || published.After == "" {
		err := fmt.Errorf("%w: Skill 已发布，但托管记录在分发前已变化", filetxn.ErrConflict)
		return SyncReport{}, &filetxn.CommitError{Files: []string{filepath.Join(root, name)}, Err: err}
	}
	var report SyncReport
	for _, agent := range manifest.Skills[name] {
		changed, err := syncSkillTargetAt(opts, name, agent, true, published.After)
		switch {
		case err != nil:
			report.Errors = append(report.Errors, fmt.Sprintf("%s / %s: %v", name, agent, err))
		case changed:
			report.Synced++
		default:
			report.Skipped++
		}
	}
	return report, nil
}
