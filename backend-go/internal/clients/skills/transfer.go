package skills

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
)

type Transfer struct {
	Name    string                 `json:"name"`
	Enabled []string               `json:"enabled,omitempty"`
	Version string                 `json:"version"`
	Files   map[string][]byte      `json:"-"`
	Modes   map[string]fs.FileMode `json:"-"`
}

func Shareable(name string) bool {
	if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:") {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		if part == backupsDirName || backupDirPattern.MatchString(part) || part == ".git" || part == ".state" || part == ".config" || part == "config.json" || part == "connection.json" || part == ".env" || strings.HasPrefix(part, ".env.") {
			return false
		}
	}
	return true
}

func ProjectRevision(dir, name string) (string, error) {
	if !ValidName(name) {
		return "", errors.New("无效的技能名称")
	}
	return directoryFingerprint(filepath.Join(dir, name))
}

func RestoreProject(opts LocationOptions, pkg Transfer, revision string) error {
	return prepareManagedInstall(opts, []Location{{Key: "project", Path: opts.ProjectDir}}, pkg.Name, "", pkg.Files, pkg.Modes, nil, "", installOptions{restoreRevision: revision})
}
