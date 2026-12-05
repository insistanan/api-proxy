package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"insistanan/api-proxy/internal/clients/filetxn"
)

type CollectionReport struct {
	Imported   int      `json:"imported"`
	Duplicates int      `json:"duplicates"`
	Errors     []string `json:"errors,omitempty"`
}

// CollectMissing 只发现、归档库中没有的 Skill；发现来源不等同于用户授权启用。
func CollectMissing(opts LocationOptions) (CollectionReport, error) {
	locations, err := Locations(opts)
	if err != nil {
		return CollectionReport{}, fmt.Errorf("解析 Skills 目录失败: %w", err)
	}
	var report CollectionReport
	seen := make(map[string]bool)
	for _, location := range locations {
		if location.Key == "project" {
			continue
		}
		if location.Error != "" {
			report.Errors = append(report.Errors, fmt.Sprintf("%s：%s", location.Agent, location.Error))
			continue
		}
		entries, err := os.ReadDir(location.Path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("扫描 %s 失败：%v", location.Path, err))
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || !ValidName(name) {
				continue
			}
			ref := Item{Name: name, Path: filepath.Join(location.Path, name)}
			content, err := ReadContent(ref)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("读取 %s 的 %s 失败：%v", location.Agent, name, err))
				continue
			}
			if parsedName, _, err := ParseFrontmatter(content); err != nil || parsedName != name {
				report.Errors = append(report.Errors, fmt.Sprintf("%s 的 %s：SKILL.md 格式无效或 name 与目录名不一致", location.Agent, name))
				continue
			}
			if seen[name] {
				report.Duplicates++
				continue
			}
			added, err := ArchiveIfMissing(opts.ProjectDir, ref)
			if err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("收集 %s 的 %s 失败：%v", location.Agent, name, err))
			}
			if err == nil || added {
				seen[name] = true
			}
			if added {
				report.Imported++
			}
		}
	}
	return report, nil
}

func Scan(location Location, projectDir string) ([]Item, error) {
	if location.Error != "" {
		return nil, errors.New(location.Error)
	}
	entries, err := os.ReadDir(location.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
			continue
		}
		path := filepath.Join(location.Path, entry.Name())
		content, err := os.ReadFile(filepath.Join(path, "SKILL.md"))
		item := Item{LocationKey: location.Key, Agent: location.Agent, Name: entry.Name(), Path: path, SourceType: location.SourceType, ReadOnly: location.ReadOnly}
		var issues []error
		if metadata, metadataErr := ReadGlobalMetadata(projectDir, item.Name); metadataErr == nil {
			item.Note = metadata.Note
			item.Group = metadata.Group
		} else {
			issues = append(issues, fmt.Errorf("读取备注失败: %w", metadataErr))
		}
		if err != nil {
			item.Issue = "缺少或无法读取 SKILL.md"
		} else {
			name, description, parseErr := ParseFrontmatter(content)
			item.Description = description
			if parseErr != nil || name != entry.Name() {
				item.Issue = "frontmatter 的 name 必须与目录名一致"
			} else {
				item.Valid = true
				item.Language = ContentLanguage(content)
				item.DisplayName = displayName(content, item.Language)
				if backup, found, backupErr := LatestBackup(projectDir, item, content); backupErr != nil {
					issues = append(issues, fmt.Errorf("读取译文失败: %w", backupErr))
				} else if found {
					item.HasTranslation = true
					item.TranslatedName, item.TranslatedDescription, item.TranslationLanguage = backup.Presentation()
				}
			}
		}
		walkErr := filepath.WalkDir(path, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() {
				return walkErr
			}
			if info, err := entry.Info(); err == nil {
				item.Size += info.Size()
				if info.ModTime().After(timeFromString(item.ModifiedAt)) {
					item.ModifiedAt = info.ModTime().Format(time.RFC3339)
				}
			} else {
				return err
			}
			return nil
		})
		if walkErr != nil {
			issues = append(issues, fmt.Errorf("扫描资源失败: %w", walkErr))
		}
		if item.Issue != "" {
			issues = append(issues, errors.New(item.Issue))
		}
		if err := errors.Join(issues...); err != nil {
			item.Issue = err.Error()
			item.Valid = false
		}
		items = append(items, item)
	}
	return items, nil
}

// RestoreProjectBackups 兼容早期仅保存 original.md 的翻译备份，
// 使其成为项目目录中可查看、可复制的标准 Skill。
func RestoreProjectBackups(root string) (resultErr error) {
	var restored []string
	defer func() {
		if resultErr != nil && len(restored) > 0 {
			resultErr = &filetxn.CommitError{Files: restored, Err: resultErr}
		}
	}()
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
			continue
		}
		skillDir := filepath.Join(root, entry.Name())
		if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		backupDirs, err := projectBackupDirectories(skillDir)
		if err != nil {
			return err
		}
		for _, backupDir := range backupDirs {
			original, err := os.ReadFile(filepath.Join(backupDir, "original.md"))
			if err != nil {
				return fmt.Errorf("读取旧备份 %s 失败: %w", backupDir, err)
			}
			name, _, err := ParseFrontmatter(original)
			if err != nil || name != entry.Name() {
				continue
			}
			if err := filetxn.Replace(filepath.Join(skillDir, "SKILL.md"), nil, original, "", 0600); err != nil {
				return err
			}
			restored = append(restored, filepath.Join(skillDir, "SKILL.md"))
			break
		}
	}
	return nil
}

// projectBackupDirectories 同时读取当前 .backups 目录和早期的扁平时间目录。
func projectBackupDirectories(skillDir string) ([]string, error) {
	entries, err := os.ReadDir(skillDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	directories := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() && backupDirPattern.MatchString(entry.Name()) {
			directories = append(directories, filepath.Join(skillDir, entry.Name()))
		}
	}
	backupRoot := filepath.Join(skillDir, backupsDirName)
	backupEntries, err := os.ReadDir(backupRoot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, entry := range backupEntries {
		if entry.IsDir() && backupDirPattern.MatchString(entry.Name()) {
			directories = append(directories, filepath.Join(backupRoot, entry.Name()))
		}
	}
	sort.Slice(directories, func(i, j int) bool { return filepath.Base(directories[i]) > filepath.Base(directories[j]) })
	return directories, nil
}

func timeFromString(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}
