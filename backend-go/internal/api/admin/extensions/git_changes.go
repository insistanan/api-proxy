package extensions

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/clients/skills"
)

type gitChangeGroup struct {
	Skill string          `json:"skill,omitempty"`
	Files []gitFileChange `json:"files"`
}

type gitFileChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// groupGitChanges 保留原始路径；按有 SKILL.md 的目录分组，也能识别已整项删除的 Skill。
func groupGitChanges(porcelain string, exportFiles []string) ([]gitChangeGroup, []string, error) {
	known := make(map[string]bool)
	markSkill := func(path string) {
		name, file, found := strings.Cut(path, "/")
		if found && skills.ValidName(name) && file == "SKILL.md" {
			known[name] = true
		}
	}
	for _, path := range exportFiles {
		markSkill(path)
	}
	var original []string
	for record := range strings.SplitSeq(porcelain, "\x00") {
		if record == "" {
			continue
		}
		if len(record) < 4 || record[2] != ' ' {
			return nil, nil, errors.New("Git 工作区变更格式无效")
		}
		original = append(original, record)
		markSkill(record[3:])
	}

	groups := make(map[string][]gitFileChange)
	for _, record := range original {
		status, path := record[:2], record[3:]
		kind := "modified"
		switch {
		case strings.Contains(status, "U") || status == "DD" || status == "AA":
			kind = "conflict"
		case strings.Contains(status, "D"):
			kind = "deleted"
		case status == "??" || strings.Contains(status, "A"):
			kind = "added"
		}
		skill, _, _ := strings.Cut(path, "/")
		if !known[skill] || !shareableExtensionPath(path) {
			skill = ""
		}
		groups[skill] = append(groups[skill], gitFileChange{Path: path, Kind: kind})
	}
	var result []gitChangeGroup
	for _, skill := range slices.Sorted(maps.Keys(groups)) {
		result = append(result, gitChangeGroup{Skill: skill, Files: groups[skill]})
	}
	return result, original, nil
}
