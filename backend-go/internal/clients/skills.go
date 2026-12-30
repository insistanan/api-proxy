package clients

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/clients/agentpaths"
	"insistanan/api-proxy/internal/clients/piagent"
	"insistanan/api-proxy/internal/clients/piroam"
	"insistanan/api-proxy/internal/clients/skills"
	"insistanan/api-proxy/internal/infra/config"
)

// SkillsAPI 聚合 skills 管理的互斥锁与项目目录解析，由 main.go 构造并注入路由，
// 替代包级全局状态；互斥锁串行化对多个 agent 技能目录的读写操作。
type SkillsAPI struct {
	OnChange     func()
	mu           sync.Mutex
	remoteCache  remoteSkillCache
	translations skillTranslations
	skillsDirFn  func() (string, error)
}

// NewSkillsAPI 创建 skills 管理 API；skillsDirFn 返回当前配置的项目 Skills 目录路径。
func NewSkillsAPI(skillsDirFn func() (string, error)) *SkillsAPI {
	return &SkillsAPI{skillsDirFn: skillsDirFn}
}

// WithLock 在 SkillsAPI 互斥锁保护下执行目录迁移或 Git 操作，避免与并发 Skill IO 竞态。
func (s *SkillsAPI) WithLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn()
}

// SyncOnStartup 在服务启动或 Git 拉取后，按项目目录中的 skills-manifest.json 自动同步到各 Agent 目录。
func (s *SkillsAPI) SyncOnStartup(expectedDirectory ...string) (skills.SyncReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, err := s.locationOptions()
	if err != nil {
		return skills.SyncReport{}, err
	}
	if len(expectedDirectory) > 0 && !config.SamePath(opts.ProjectDir, expectedDirectory[0]) {
		return skills.SyncReport{}, fmt.Errorf("Skills 目录已切换，未同步其他仓库；请刷新后重试同步")
	}
	return skills.SyncManifestToAgents(opts)
}

func (s *SkillsAPI) locationOptions() (skills.LocationOptions, error) {
	projectDir := ""
	if s.skillsDirFn != nil {
		resolved, err := s.skillsDirFn()
		if err != nil {
			return skills.LocationOptions{}, fmt.Errorf("解析项目 Skills 目录失败: %w", err)
		}
		projectDir = resolved
	}
	path, err := agentpaths.OpenCodeConfig()
	if err != nil {
		return skills.LocationOptions{}, err
	}
	return skills.LocationOptions{
		OpenCodeSkillsDir: filepath.Join(filepath.Dir(path), "skills"),
		PiSkillsDir:       piSkillsDir(),
		PiRoamSkillsDir:   piRoamSkillsDir(),
		ProjectDir:        projectDir,
	}, nil
}

func (s *SkillsAPI) managedLocations() (skills.LocationOptions, map[string]skills.Location, error) {
	opts, err := s.locationOptions()
	if err != nil {
		return opts, nil, operationFailure("internal", err.Error(), "")
	}
	locations, err := skills.BaseLocations(opts)
	if err != nil {
		return opts, nil, operationFailure("internal", err.Error(), "")
	}
	byKey := make(map[string]skills.Location, len(locations))
	for _, location := range locations {
		byKey[location.Key] = location
	}
	return opts, byKey, nil
}

// 目录解析和使用在同一次持锁期间完成，避免目录切换穿过读写操作。
func (s *SkillsAPI) withLocations(run func(skills.LocationOptions) (any, error)) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, err := s.locationOptions()
	if err != nil {
		return nil, operationFailure("internal", err.Error(), "")
	}
	return run(opts)
}

func (s *SkillsAPI) withReference(req SkillReferenceRequest, run func(skills.LocationOptions, skills.Item) (any, error)) (any, error) {
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		ref, err := skills.Resolve(req.LocationKey, req.Name, opts)
		if err != nil {
			return nil, invalidClientInput(err)
		}
		return run(opts, ref)
	})
}

func (s *SkillsAPI) withManagedLocations(run func(skills.LocationOptions, map[string]skills.Location) (any, error)) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, locations, err := s.managedLocations()
	if err != nil {
		return nil, err
	}
	return run(opts, locations)
}

func skillTargetLocations(locations map[string]skills.Location, targets []string, source string) ([]skills.Location, error) {
	action, readOnlyHint := "复制", ""
	if source == "" {
		action, readOnlyHint = "安装", "，请选择用户 Skill 目录"
		targets = skills.EnsureProjectTarget(targets)
	}
	result := make([]skills.Location, 0, len(targets))
	for _, target := range targets {
		location, ok := locations[target]
		if !ok {
			return nil, operationFailure("invalid", fmt.Sprintf("未知%s目标: %s", action, target), "")
		}
		if location.ReadOnly {
			return nil, operationFailure("invalid", fmt.Sprintf("%s目标 %s 为只读目录%s", action, location.Agent, readOnlyHint), "")
		}
		if target == source {
			return nil, operationFailure("invalid", "复制目标不能与来源相同", "")
		}
		result = append(result, location)
	}
	return result, nil
}

func piSkillsDir() string {
	if dir, err := piagent.ResolveConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "skills")
	}
	return ""
}

func piRoamSkillsDir() string {
	if dir, err := piroam.SharedSkillsDir(); err == nil && dir != "" {
		return dir
	}
	return ""
}

type SkillImportRequest struct {
	FileName      string   `json:"fileName"`
	ContentBase64 string   `json:"contentBase64"`
	Targets       []string `json:"targets"`
}

type SkillReferenceRequest struct {
	LocationKey string `json:"locationKey"`
	Name        string `json:"name"`
}

type SkillBackupRequest struct {
	LocationKey string `json:"locationKey"`
	Name        string `json:"name"`
	Original    string `json:"original"`
	Translated  string `json:"translated"`
	Model       string `json:"model"`
	ChannelName string `json:"channelName"`
	Automatic   bool   `json:"automatic"`
}

type SkillNoteRequest struct {
	Name string `json:"name"`
	Note string `json:"note"`
}

type SkillGroupRequest struct {
	Names []string `json:"names"`
	Group string   `json:"group"`
}

type SkillCopyRequest struct {
	LocationKey string   `json:"locationKey"`
	Name        string   `json:"name"`
	Targets     []string `json:"targets"`
}

type SkillToggleRequest struct {
	Name    string `json:"name"`
	Agent   string `json:"agent"`
	Enabled *bool  `json:"enabled"`
}

type SkillCatalog struct {
	Locations     []skills.Location   `json:"locations"`
	Skills        []skills.Item       `json:"skills"`
	Manifest      map[string][]string `json:"manifest"`
	ManagedAgents []string            `json:"managedAgents"`
}

func (s *SkillsAPI) List() (any, error) { return s.Catalog() }

// Catalog 仅枚举当前运行用户的已知 Agent Skill 目录。
func (s *SkillsAPI) Catalog() (*SkillCatalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, err := s.locationOptions()
	if err != nil {
		return nil, operationFailure("internal", err.Error(), "")
	}
	locations, err := skills.Locations(opts)
	if err != nil {
		return nil, operationFailure("internal", fmt.Sprintf("解析 Skills 目录失败: %v", err), "")
	}

	remote, err := skills.ProjectRemoteInstallations(opts.ProjectDir)
	if err != nil {
		return nil, clientFileError(err)
	}
	items := make([]skills.Item, 0)
	for index, location := range locations {
		found, err := skills.Scan(location, opts.ProjectDir)
		if err != nil {
			locations[index].Error = err.Error()
			continue
		}
		if location.Key == "project" {
			for i := range found {
				found[i].Repository = remote[found[i].Name].Source.Repository
			}
		}
		items = append(items, found...)
	}
	manifest, err := skills.ReadManifest(opts.ProjectDir)
	if err != nil {
		return nil, operationFailure("internal", err.Error(), "")
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Agent == items[j].Agent {
			return items[i].Name < items[j].Name
		}
		return items[i].Agent < items[j].Agent
	})
	return &SkillCatalog{Locations: locations, Skills: items, Manifest: manifest.Skills, ManagedAgents: skills.ManagedAgentKeys}, nil
}

func (s *SkillsAPI) GetContent(req SkillReferenceRequest) (any, error) {
	return s.withReference(req, func(opts skills.LocationOptions, ref skills.Item) (any, error) {
		content, err := skills.ReadContent(ref)
		if err != nil {
			return nil, operationFailure("internal", fmt.Sprintf("读取 Skill 失败: %v", err), "")
		}
		return map[string]any{"content": string(content), "path": skills.ContentPath(ref), "language": skills.ContentLanguage(content)}, nil
	})
}

// GetLatestSkillBackup 返回与当前内容匹配的最近一份译文。
// 相同原文的不同 Agent 副本共享译文；原文内容变化时不恢复旧译文。
func (s *SkillsAPI) GetLatestBackup(req SkillReferenceRequest) (any, error) {
	return s.withReference(req, func(opts skills.LocationOptions, ref skills.Item) (any, error) {
		original, err := skills.ReadContent(ref)
		if err != nil {
			return nil, operationFailure("internal", fmt.Sprintf("读取原 Skill 失败: %v", err), "")
		}
		backup, found, err := skills.LatestBackup(opts.ProjectDir, ref, original)
		if err != nil {
			return nil, operationFailure("internal", fmt.Sprintf("读取翻译备份失败: %v", err), "")
		}
		if !found {
			return map[string]any{"found": false}, nil
		}
		name, description, language := backup.Presentation()
		return map[string]any{
			"found": true, "translated": backup.Translated, "path": backup.Path,
			"createdAt": backup.Metadata.CreatedAt, "model": backup.Metadata.Model, "channelName": backup.Metadata.ChannelName,
			"translatedName": name, "translatedDescription": description, "translationLanguage": language,
		}, nil
	})
}

// UpdateNote 保存项目级备注。同名 Skill 无论位于哪个 Agent 目录都会读取这份备注。
// 备注保存为读改写，避免覆盖已设置的分组。
func (s *SkillsAPI) UpdateNote(req SkillNoteRequest) (any, error) {
	if !skills.ValidName(req.Name) {
		return nil, operationFailure("invalid", "Skill 名称必须为小写字母、数字和连字符", "")
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > 500 {
		return nil, operationFailure("invalid", "备注不能超过 500 个字符", "")
	}
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		metadata, err := skills.ReadGlobalMetadata(opts.ProjectDir, req.Name)
		if err != nil {
			return nil, clientFileError(fmt.Errorf("读取 Skill 备注失败: %w", err))
		}
		metadata.Note = note
		metadata.UpdatedAt = time.Now().Format(time.RFC3339)
		if err := skills.WriteGlobalMetadata(opts.ProjectDir, req.Name, metadata); err != nil {
			return nil, clientFileError(fmt.Errorf("保存 Skill 备注失败: %w", err))
		}
		return map[string]any{"success": true, "note": note}, nil
	})
}

// SetGroup 把一批 Skill 归入同一分组，group 为空表示清除分组。
func (s *SkillsAPI) SetGroup(req SkillGroupRequest) (any, error) {
	group, err := skills.NormalizeGroupName(req.Group)
	if err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		if err := skills.SetSkillGroup(opts.ProjectDir, req.Names, group); err != nil {
			return nil, clientFileError(fmt.Errorf("保存 Skill 分组失败: %w", err))
		}
		return map[string]any{"success": true, "group": group, "names": req.Names}, nil
	})
}

func (s *SkillsAPI) Consolidate() (any, error) {
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		report, err := skills.CollectMissing(opts)
		if err != nil {
			return nil, clientFileError(err)
		}
		return report, nil
	})
}

// Archive 在翻译外部 Skill 前归档原文及资源，不覆盖库内同名副本。
func (s *SkillsAPI) Archive(req SkillReferenceRequest) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opts, err := s.locationOptions()
	if err != nil {
		return nil, clientFileError(err)
	}
	ref, err := skills.Resolve(req.LocationKey, req.Name, opts)
	if err != nil {
		return nil, invalidClientInput(err)
	}
	added, err := skills.ArchiveIfMissing(opts.ProjectDir, ref)
	if err != nil {
		return nil, clientFileError(err)
	}
	return map[string]any{"archived": added}, nil
}

// StartMaintenance 按独立频率补齐客户端目录、收集本机 Skill，退出时等待正在执行的文件操作。
func (s *SkillsAPI) StartMaintenance(schedules ...func() config.ScheduleSettings) func() error {
	schedule := config.DefaultScheduleSettings
	if len(schedules) > 0 {
		schedule = schedules[0]
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		lastRepair, lastCollect := time.Now(), time.Now()
		for {
			var collectDue bool
			select {
			case <-stop:
				return
			case <-tick.C:
				settings := schedule()
				collectDue = time.Since(lastCollect) >= time.Duration(settings.SkillsCollectMinutes)*time.Minute
				if !collectDue && time.Since(lastRepair) < time.Duration(settings.SkillsRepairMinutes)*time.Minute {
					continue
				}
				if collectDue {
					lastCollect = time.Now()
				} else {
					lastRepair = time.Now()
				}
			}
			err := s.WithLock(func() error {
				select {
				case <-stop:
					return nil
				default:
				}
				opts, err := s.locationOptions()
				if err != nil {
					return err
				}
				if collectDue {
					report, err := skills.CollectMissing(opts)
					if report.Imported > 0 {
						if s.OnChange != nil {
							s.OnChange()
						}
						log.Printf("[Skills-Collect] 已收集 %d 个新 Skill", report.Imported)
					}
					for _, issue := range report.Errors {
						log.Printf("[Skills-Collect] %s", issue)
					}
					return err
				}
				report, err := skills.RepairMissingTargets(opts)
				if report.Synced > 0 {
					if s.OnChange != nil {
						s.OnChange()
					}
					log.Printf("[Skills-Sync] 已补齐 %d 个客户端副本", report.Synced)
				}
				for _, issue := range report.Errors {
					log.Printf("[Skills-Sync] 补齐失败：%s", issue)
				}
				return err
			})
			if err != nil {
				log.Printf("[Skills-Maintenance] 定期维护失败：%v", err)
			}
		}
	}()
	return func() error {
		close(stop)
		<-done
		return nil
	}
}

func (s *SkillsAPI) Import(req SkillImportRequest) (any, error) {
	content, err := base64.StdEncoding.DecodeString(req.ContentBase64)
	if err != nil || len(content) == 0 {
		return nil, operationFailure("invalid", "导入文件内容无效", "")
	}
	if len(content) > skills.MaxImportBytes {
		return nil, operationFailure("invalid", "导入文件不能超过 20 MB", "")
	}

	return s.withManagedLocations(func(opts skills.LocationOptions, locations map[string]skills.Location) (any, error) {

		modes := make(map[string]fs.FileMode)
		files, skillName, err := skills.ParseImported(req.FileName, content, modes)
		if err != nil {
			return nil, operationFailure("invalid", err.Error(), "")
		}
		targetLocations, err := skillTargetLocations(locations, req.Targets, "")
		if err != nil {
			return nil, err
		}
		if err := skills.InstallManaged(opts, targetLocations, skillName, files, modes); err != nil {
			return nil, clientFileError(err)
		}
		return map[string]any{"success": true, "name": skillName}, nil
	})
}

func (s *SkillsAPI) Delete(req SkillReferenceRequest) (any, error) {
	return s.withReference(req, func(opts skills.LocationOptions, ref skills.Item) (any, error) {
		if ref.ReadOnly {
			return nil, operationFailure("invalid", "该 Skill 来自插件缓存或内置目录，不能直接删除；请通过原 Agent 的插件管理功能移除", "")
		}
		if err := skills.DeleteManaged(opts, ref); err != nil {
			return nil, clientFileError(err)
		}
		return map[string]any{"success": true}, nil
	})
}

// CopySkill 将用户目录中的 Skill（包含 SKILL.md 及其 references/scripts 等资源）复制到其他可写 Agent 目录。
// 插件缓存和内置 Skill 是外部管理的只读来源，不允许作为复制源或复制目标。
func (s *SkillsAPI) Copy(req SkillCopyRequest) (any, error) {
	if len(req.Targets) == 0 {
		return nil, operationFailure("invalid", "至少选择一个复制目标", "")
	}

	return s.withManagedLocations(func(opts skills.LocationOptions, locations map[string]skills.Location) (any, error) {
		sourceLocation, exists := locations[req.LocationKey]
		if !exists {
			return nil, operationFailure("invalid", "未知 Skill 来源目录", "")
		}
		if sourceLocation.ReadOnly {
			return nil, operationFailure("invalid", "内置或插件 Skill 为只读来源，不能复制；请先复制用户目录中的 Skill", "")
		}
		if !skills.ValidName(req.Name) {
			return nil, operationFailure("invalid", "Skill 名称必须为小写字母、数字和连字符", "")
		}
		sourcePath := filepath.Join(sourceLocation.Path, req.Name)
		if filepath.Dir(sourcePath) != filepath.Clean(sourceLocation.Path) {
			return nil, operationFailure("invalid", "Skill 路径无效", "")
		}
		targetLocations, err := skillTargetLocations(locations, req.Targets, req.LocationKey)
		if err != nil {
			return nil, err
		}
		if err := skills.CopyManaged(opts, targetLocations, req.Name, sourcePath); err != nil {
			return nil, clientFileError(err)
		}
		return map[string]any{"success": true, "name": req.Name, "targets": req.Targets}, nil
	})
}

// Toggle 切换单个项目 Skill 在指定 Agent 上的启用状态，并立即写入 manifest 与对应 Agent 目录。
func (s *SkillsAPI) Toggle(req SkillToggleRequest) (any, error) {
	if req.Enabled == nil {
		return nil, operationFailure("invalid", "Skill 开关请求无效", "")
	}
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		manifest, err := skills.ToggleAgent(opts, req.Name, req.Agent, *req.Enabled)
		if err != nil {
			return nil, clientFileError(err)
		}
		return map[string]any{"success": true, "manifest": manifest.Skills}, nil
	})
}

// Sync 按项目目录中的 skills-manifest.json 全量同步 Skill 到各 Agent 目录。
func (s *SkillsAPI) Sync() (any, error) {
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		report, err := skills.SyncManifestToAgents(opts)
		if err != nil {
			return nil, clientFileError(fmt.Errorf("同步 Skills 失败: %w", err))
		}
		return map[string]any{"success": len(report.Errors) == 0, "report": report}, nil
	})
}

// BackupSkill 将原文和翻译文本并列保存，并同步项目目录副本，不回写来源 Agent 的 SKILL.md。
func (s *SkillsAPI) Backup(req SkillBackupRequest) (any, error) {
	if strings.TrimSpace(req.Translated) == "" {
		return nil, operationFailure("invalid", "翻译文本不能为空", "")
	}
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		ref, err := skills.Resolve(req.LocationKey, req.Name, opts)
		if err != nil {
			return nil, operationFailure("invalid", err.Error(), "")
		}
		original, err := skills.ReadContent(ref)
		if err != nil {
			return nil, operationFailure("internal", fmt.Sprintf("读取原 Skill 失败: %v", err), "")
		}
		if req.Original == "" || skills.ContentSHA256([]byte(req.Original)) != skills.ContentSHA256(original) {
			return nil, operationFailure("conflict", "原 Skill 已变更，请重新打开后再保存译文", "")
		}
		if req.Automatic {
			if err := skills.ValidateTranslation(ref.Name, original, req.Translated); err != nil {
				return nil, operationFailure("translation", err.Error(), "")
			}
		}
		backupDir, err := skills.SaveTranslationBackup(opts.ProjectDir, ref, original, skills.BackupInput{
			Translated: req.Translated, Model: req.Model, ChannelName: req.ChannelName,
		})
		if err != nil {
			return nil, clientFileError(err)
		}
		name, description, language := (skills.Backup{Translated: req.Translated}).Presentation()
		return map[string]any{"success": true, "path": backupDir, "translatedName": name, "translatedDescription": description, "translationLanguage": language}, nil
	})
}
