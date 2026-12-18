package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type OfficialState struct {
	Installed       string   `json:"installed"`
	Revision        string   `json:"revision"`
	Conflict        bool     `json:"conflict"`
	ConflictReason  string   `json:"conflictReason,omitempty"`
	Update          bool     `json:"update"`
	ProjectPath     string   `json:"projectPath,omitempty"`
	ExistingTargets []string `json:"existingTargets,omitempty"`
}

func newerRelease(target, current string) bool {
	a, b := strings.Split(target, "."), strings.Split(current, ".")
	if len(a) != 3 || len(b) != 3 {
		return false
	}
	for i := range a {
		x, e := strconv.Atoi(a[i])
		y, f := strconv.Atoi(b[i])
		if e != nil || f != nil {
			return false
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func InspectOfficial(opts LocationOptions, name, version string) (OfficialState, error) {
	state, err := readOwnership(opts.ProjectDir)
	if err != nil {
		return OfficialState{}, err
	}
	root, err := resolveProjectDir(opts.ProjectDir)
	if err != nil {
		return OfficialState{}, err
	}
	projectPath := filepath.Join(root, name)
	rev, err := directoryFingerprint(projectPath)
	if err != nil {
		return OfficialState{}, err
	}
	// 检查各受管 Agent 目录是否已有同名目录，便于前端展示受影响范围。
	locations, err := BaseLocations(opts)
	if err != nil {
		return OfficialState{}, err
	}
	existingTargets := make([]string, 0, len(locations))
	for _, loc := range locations {
		if !IsManagedAgentKey(loc.Key) {
			continue
		}
		_, statErr := os.Lstat(filepath.Join(loc.Path, name))
		if statErr == nil {
			existingTargets = append(existingTargets, loc.Key)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return OfficialState{}, statErr
		}
	}
	if rev == "" {
		return OfficialState{
			ProjectPath:     projectPath,
			ExistingTargets: existingTargets,
		}, nil
	}
	entry := state.Entries["project:"+name]
	var conflict bool
	var reason string
	switch {
	case entry.OfficialVersion == "":
		conflict = true
		reason = "unmanaged"
	case rev != entry.After:
		conflict = true
		reason = "modified"
	}
	return OfficialState{
		Installed:       entry.OfficialVersion,
		Revision:        rev,
		Conflict:        conflict,
		ConflictReason:  reason,
		Update:          newerRelease(version, entry.OfficialVersion),
		ProjectPath:     projectPath,
		ExistingTargets: existingTargets,
	}, nil
}

func InstallOfficial(opts LocationOptions, selected []Location, name, version, revision string, files map[string][]byte, overwrite bool) error {
	info, err := InspectOfficial(opts, name, version)
	if err != nil {
		return err
	}
	if info.Revision != revision {
		return errors.New("本地技能文件已发生变化，请刷新后重试")
	}
	if !overwrite && (info.Conflict || (info.Installed != "" && !info.Update)) {
		return errors.New("技能已存在冲突或已是最新版本；如需覆盖请确认覆盖安装")
	}
	manifest, err := ReadManifest(opts.ProjectDir)
	if err != nil {
		return err
	}
	locations, err := installLocations(opts, selected, name, "", manifest.Skills[name])
	if err != nil {
		return err
	}
	return prepareManagedInstall(opts, locations, name, "", files, nil, nil, revision, installOptions{
		officialVersion: version,
		forceOverwrite:  overwrite,
	})
}
