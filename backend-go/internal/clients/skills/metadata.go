package skills

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

// BackupInput 是保存译文备份所需的调用方输入（HTTP 层去壳后传入）。
type BackupInput struct {
	Translated  string
	Model       string
	ChannelName string
}

// SaveTranslationBackup 在项目目录保存原文和译文，只读来源的译文单独保存。
func SaveTranslationBackup(projectDir string, ref Item, original []byte, input BackupInput) (result string, resultErr error) {
	var archived string
	defer func() {
		if resultErr != nil && archived != "" {
			resultErr = &filetxn.CommitError{Files: []string{archived}, Err: resultErr}
		}
	}()
	backupRoot, err := projectBackupRoot(projectDir, ref)
	if err != nil {
		return "", err
	}
	if !ref.ReadOnly && ref.LocationKey != "project" {
		added, err := ArchiveIfMissing(projectDir, ref)
		if added {
			archived = filepath.Dir(backupRoot)
		}
		if err != nil {
			return "", fmt.Errorf("归档项目 Skill 失败: %w", err)
		}
	}
	createdAt := time.Now()
	backupDir := filepath.Join(backupRoot, createdAt.Format("20060102-150405.000000000"))
	metadata := codec.MustMarshalIndent(BackupMetadata{
		Name: ref.Name, SourcePath: ContentPath(ref), SourceSHA256: ContentSHA256(original), Agent: ref.Agent,
		Model: strings.TrimSpace(input.Model), ChannelName: strings.TrimSpace(input.ChannelName), CreatedAt: createdAt.Format(time.RFC3339),
	}, "", "  ")
	if err := os.MkdirAll(backupRoot, 0700); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	staging, err := os.MkdirTemp(backupRoot, ".backup-stage-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err := os.RemoveAll(staging); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("清理备份暂存目录失败: %w", err))
		}
	}()
	if err := filetxn.Replace(filepath.Join(staging, "original.md"), nil, original, "", 0600); err != nil {
		return "", fmt.Errorf("保存原文备份失败: %w", err)
	}
	if err := filetxn.Replace(filepath.Join(staging, "translated.md"), nil, []byte(input.Translated), "", 0600); err != nil {
		return "", fmt.Errorf("保存译文备份失败: %w", err)
	}
	if err := filetxn.Replace(filepath.Join(staging, "metadata.json"), nil, append(metadata, '\n'), "", 0600); err != nil {
		return "", fmt.Errorf("保存备份元数据失败: %w", err)
	}
	if _, err := os.Lstat(backupDir); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return "", errors.New("备份目录已存在，请重新保存")
		}
		return "", err
	}
	if err := atomicfile.RenameDirectory(staging, backupDir); err != nil {
		if atomicfile.IsCommitted(err) {
			return backupDir, &filetxn.CommitError{Files: []string{backupDir}, Err: err}
		}
		return "", err
	}
	return backupDir, nil
}

func metadataPath(projectDir, name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", errors.New("Skill 名称无效")
	}
	root, err := resolveProjectDir(projectDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, ".metadata", name+".json"), nil
}

// ReadGlobalMetadata 读取项目级 Skill 元数据；不存在时返回零值。
func ReadGlobalMetadata(projectDir, name string) (GlobalMetadata, error) {
	path, err := metadataPath(projectDir, name)
	if err != nil {
		return GlobalMetadata{}, err
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return GlobalMetadata{}, nil
	}
	if err != nil {
		return GlobalMetadata{}, err
	}
	var metadata *GlobalMetadata
	if err := json.Unmarshal(content, &metadata); err != nil {
		return GlobalMetadata{}, err
	}
	if metadata == nil {
		return GlobalMetadata{}, errors.New("Skill 备注必须是对象，不能是 null")
	}
	return *metadata, nil
}

// SetSkillGroup 把一批 Skill 归入同一分组（group 为空表示清除分组），
// 保留各自已有的备注；单个失败不阻断其余，最终汇总报错。
func SetSkillGroup(projectDir string, names []string, group string) error {
	group, err := NormalizeGroupName(group)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return errors.New("至少选择一个 Skill")
	}
	unique := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !ValidName(name) {
			return fmt.Errorf("Skill 名称无效: %s", name)
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		unique = append(unique, name)
	}
	now := time.Now().Format(time.RFC3339)
	var writeErrors []error
	for _, name := range unique {
		metadata, err := ReadGlobalMetadata(projectDir, name)
		if err != nil {
			writeErrors = append(writeErrors, fmt.Errorf("读取 %s 元数据失败: %w", name, err))
			continue
		}
		metadata.Group = group
		metadata.UpdatedAt = now
		if err := WriteGlobalMetadata(projectDir, name, metadata); err != nil {
			writeErrors = append(writeErrors, fmt.Errorf("保存 %s 分组失败: %w", name, err))
		}
	}
	return errors.Join(writeErrors...)
}

func WriteGlobalMetadata(projectDir, name string, metadata GlobalMetadata) error {
	path, err := metadataPath(projectDir, name)
	if err != nil {
		return err
	}
	previous, err := filetxn.Read(path)
	if err != nil {
		return err
	}
	content := codec.MustMarshalIndent(metadata, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return filetxn.Replace(path, previous, append(content, '\n'), "", 0600)
}

func projectBackupRoot(projectDir string, ref Item) (string, error) {
	name := ref.Name
	if !namePattern.MatchString(name) {
		return "", errors.New("Skill 名称无效")
	}
	root, err := resolveProjectDir(projectDir)
	if err != nil {
		return "", err
	}
	if ref.ReadOnly {
		root = filepath.Join(root, ".state", "translations")
	}
	return filepath.Join(root, name, backupsDirName), nil
}

type Backup struct {
	Translated string
	Path       string
	Metadata   BackupMetadata
}

func (b Backup) Presentation() (name, description, language string) {
	content := []byte(b.Translated)
	language = ContentLanguage(content)
	name = displayName(content, language)
	if _, desc, err := ParseFrontmatter(content); err == nil {
		description = desc
	}
	return
}

func LatestBackup(projectDir string, ref Item, original []byte) (Backup, bool, error) {
	backupRoot, err := projectBackupRoot(projectDir, ref)
	if err != nil {
		return Backup{}, false, err
	}
	entries, err := projectBackupDirectories(filepath.Dir(backupRoot))
	if err != nil {
		return Backup{}, false, err
	}
	if ref.ReadOnly {
		// 兼容以往保存在项目同名副本下的译文。
		legacy, err := projectBackupRoot(projectDir, Item{Name: ref.Name})
		if err != nil {
			return Backup{}, false, err
		}
		older, err := projectBackupDirectories(filepath.Dir(legacy))
		if err != nil {
			return Backup{}, false, err
		}
		entries = append(entries, older...)
	}
	expectedHash := ContentSHA256(original)
	for _, backupPath := range entries {
		metadataBytes, err := os.ReadFile(filepath.Join(backupPath, "metadata.json"))
		if err != nil {
			return Backup{}, false, fmt.Errorf("读取备份 %s 元数据失败: %w", backupPath, err)
		}
		var metadata BackupMetadata
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return Backup{}, false, fmt.Errorf("备份 %s 元数据损坏: %w", backupPath, err)
		}
		// 自动选择必须能证明原文一致；无摘要的旧备份仍可手动查看。
		if metadata.SourceSHA256 != expectedHash {
			continue
		}
		translated, err := os.ReadFile(filepath.Join(backupPath, "translated.md"))
		if errors.Is(err, fs.ErrNotExist) {
			translated, err = os.ReadFile(filepath.Join(backupPath, "translated.zh-CN.md"))
		}
		if err != nil {
			return Backup{}, false, fmt.Errorf("读取备份 %s 译文失败: %w", backupPath, err)
		}
		if strings.TrimSpace(string(translated)) == "" {
			return Backup{}, false, fmt.Errorf("备份 %s 的译文为空", backupPath)
		}
		return Backup{Translated: string(translated), Path: backupPath, Metadata: metadata}, true, nil
	}
	return Backup{}, false, nil
}

func ContentSHA256(content []byte) string {
	sum := sha256.Sum256(content)
	return fmt.Sprintf("%x", sum)
}
