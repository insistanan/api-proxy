package skills

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type importZipEntry struct {
	name    string
	content string
	mode    fs.FileMode
}

func makeImportZip(t *testing.T, entries []importZipEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.mode != 0 {
			header.SetMode(entry.mode)
		}
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(entry.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestParseImportedZip_RejectsAmbiguousOrUnsafePackages(t *testing.T) {
	const skill = "---\nname: demo\ndescription: 示例\n---\n"
	for _, test := range []struct {
		name    string
		entries []importZipEntry
		wantErr string
	}{
		{
			name: "同级 Skill 没有主入口",
			entries: []importZipEntry{
				{name: "first/SKILL.md", content: skill},
				{name: "second/SKILL.md", content: skill},
			},
			wantErr: "多个独立的 Skill",
		},
		{
			name: "不同深度的独立 Skill",
			entries: []importZipEntry{
				{name: "export/second/SKILL.md", content: skill},
				{name: "first/SKILL.md", content: skill},
			},
			wantErr: "多个独立的 Skill",
		},
		{
			name: "目录前缀相同但并非子目录",
			entries: []importZipEntry{
				{name: "demo/SKILL.md", content: skill},
				{name: "demo-extra/subskills/child/SKILL.md", content: skill},
			},
			wantErr: "多个独立的 Skill",
		},
		{
			name: "主入口无效时不改用子 Skill",
			entries: []importZipEntry{
				{name: "demo/SKILL.md", content: "无效主入口"},
				{name: "demo/subskills/child/SKILL.md", content: skill},
			},
			wantErr: "必须以 YAML frontmatter 开头",
		},
		{
			name: "子 Skill 路径越界",
			entries: []importZipEntry{
				{name: "demo/SKILL.md", content: skill},
				{name: "demo/subskills/../../escape/SKILL.md", content: skill},
			},
			wantErr: "ZIP 路径无效",
		},
		{
			name: "子 Skill 大小写路径重复",
			entries: []importZipEntry{
				{name: "demo/SKILL.md", content: skill},
				{name: "demo/subskills/child/SKILL.md", content: skill},
				{name: "demo/subskills/child/skill.md", content: skill},
			},
			wantErr: "ZIP 路径重复",
		},
		{
			name: "子 Skill 包含符号链接",
			entries: []importZipEntry{
				{name: "demo/SKILL.md", content: skill},
				{name: "demo/subskills/child/SKILL.md", content: "../../../SKILL.md", mode: fs.ModeSymlink | 0777},
			},
			wantErr: "ZIP 不支持链接或特殊文件",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, err := ParseImported("demo.zip", makeImportZip(t, test.entries))
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("期望错误 %q，得到 %v", test.wantErr, err)
			}
		})
	}
}

func TestParseImportedZip_InstallsNestedSkills(t *testing.T) {
	entries := []importZipEntry{
		{name: "demo/SKILL.md", content: "---\nname: demo\ndescription: 主 Skill\n---\n"},
		{name: "demo/subskills/child/SKILL.md", content: "---\nname: child\ndescription: 子 Skill\n---\n"},
		{name: "demo/subskills/child/scripts/run.py", content: "print('child')"},
	}
	files, name, err := ParseImported("demo.zip", makeImportZip(t, entries))
	if err != nil {
		t.Fatal(err)
	}
	locations := []Location{
		{Key: "project", Path: t.TempDir()},
		{Key: "agents", Path: t.TempDir()},
	}
	staged, err := stageInstallTargets(locations, name, "", files, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, item := range staged {
			item.abort()
		}
	}()
	if err := commitInstalls(staged); err != nil {
		t.Fatal(err)
	}
	for _, location := range locations {
		for _, entry := range entries {
			file := filepath.Join(location.Path, filepath.FromSlash(entry.name))
			content, err := os.ReadFile(file)
			if err != nil || string(content) != entry.content {
				t.Fatalf("主 Skill 或子 Skill 未完整安装: %s，err=%v", file, err)
			}
		}
		assertNoSkillTempEntries(t, location.Path)
	}
}

func TestParseImportedZip_NestedSkills(t *testing.T) {
	const mainSkill = "---\nname: generate-image\ndescription: 生图\n---\n"
	const childSkill = "---\nname: photo-visual-id\ndescription: 照片分析\n---\n"
	for _, prefix := range []string{"", "generate-image/", "export/skills/generate-image/"} {
		t.Run("prefix="+prefix, func(t *testing.T) {
			entries := []importZipEntry{
				{name: prefix + "a/SKILL.md", content: childSkill},
				{name: prefix + "subskills/photo-visual-id/SKILL.md", content: childSkill},
				{name: prefix + "subskills/photo-visual-id/scripts/analyze.py", content: "print('分析')", mode: 0755},
				{name: prefix + "SKILL.md", content: mainSkill},
				{name: prefix + "subskills/image-style-distill/SKILL.md", content: "---\nname: image-style-distill\ndescription: 风格蒸馏\n---\n"},
				{name: prefix + "references/styles.md", content: "风格参考"},
			}
			modes := make(map[string]fs.FileMode)
			files, name, err := ParseImported("generate-image.zip", makeImportZip(t, entries), modes)
			if err != nil {
				t.Fatalf("包含子 Skill 的 ZIP 应允许安装: %v", err)
			}
			if name != "generate-image" || len(files) != len(entries) {
				t.Fatalf("主 Skill 或文件数错误: name=%q files=%d", name, len(files))
			}
			for _, entry := range entries {
				relative := entry.name[len(prefix):]
				if string(files[relative]) != entry.content {
					t.Fatalf("资源未完整保留: %s", relative)
				}
			}
			if modes["subskills/photo-visual-id/scripts/analyze.py"] != 0711 {
				t.Fatalf("子 Skill 脚本执行权限丢失: %v", modes)
			}
		})
	}
}
