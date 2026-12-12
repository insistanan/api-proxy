package skills

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

type OfficialState struct {
	Installed string `json:"installed"`
	Revision  string `json:"revision"`
	Conflict  bool   `json:"conflict"`
	Update    bool   `json:"update"`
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
	rev, err := directoryFingerprint(filepath.Join(opts.ProjectDir, name))
	if err != nil || rev == "" {
		return OfficialState{}, err
	}
	entry := state.Entries["project:"+name]
	return OfficialState{entry.OfficialVersion, rev, entry.OfficialVersion == "" || rev != entry.After, newerRelease(version, entry.OfficialVersion)}, nil
}

func InstallOfficial(opts LocationOptions, selected []Location, name, version, revision string, files map[string][]byte) error {
	info, err := InspectOfficial(opts, name, version)
	if err != nil {
		return err
	}
	if info.Conflict || info.Revision != revision || info.Installed != "" && !info.Update {
		return errors.New("技能版本或本地文件有变化，请刷新后检查冲突")
	}
	manifest, err := ReadManifest(opts.ProjectDir)
	if err != nil {
		return err
	}
	locations, err := installLocations(opts, selected, name, "", manifest.Skills[name])
	if err != nil {
		return err
	}
	return prepareManagedInstall(opts, locations, name, "", files, nil, nil, revision, installOptions{officialVersion: version})
}
