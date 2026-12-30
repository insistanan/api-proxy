package builtinskills

import (
	"embed"
	"io/fs"
	"strings"
)

type Package struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Version      string `json:"version"`
	Requirements string `json:"requirements"`
}

var Catalog = []Package{
	{"generate-image", "图片生成", "1.2.0", "Node.js 18+，视觉分析另需 Python 与图像依赖"},
	{"web-research", "联网研究", "1.2.0", "Node.js 18+"},
	{"agent-orchestration", "智能体编排", "4.8.0", "与网关使用同一系统用户。OpenCode 2.x、Codex CLI 和 Pi RPC 需 Python 3.10+；受管 Claude Code 需支持 SDK MCP"},
}

//go:embed skills/generate-image/SKILL.md skills/generate-image/references/*.md skills/generate-image/config.example.json
//go:embed skills/generate-image/scripts/*.mjs skills/generate-image/scripts/*.py
//go:embed skills/generate-image/subskills/*/SKILL.md skills/generate-image/subskills/*/references/*.md skills/generate-image/subskills/*/scripts/*.py
//go:embed skills/web-research/SKILL.md skills/web-research/references/*.md skills/web-research/scripts/*.mjs
//go:embed skills/agent-orchestration/SKILL.md skills/agent-orchestration/scripts/flow.py skills/agent-orchestration/references/*.md
//go:embed skills/agent-orchestration/pi-roam/*
var assets embed.FS

func (p Package) Files() (map[string][]byte, error) {
	files := map[string][]byte{}
	root := "skills/" + p.ID
	err := fs.WalkDir(assets, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(path, root+"/")] = raw
		return nil
	})
	return files, err
}
