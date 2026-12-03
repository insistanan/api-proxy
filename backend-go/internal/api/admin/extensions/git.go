package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	adminshared "insistanan/api-proxy/internal/api/admin/shared"
	"insistanan/api-proxy/internal/clients"
	extensionfiles "insistanan/api-proxy/internal/clients/extensions"
	"insistanan/api-proxy/internal/clients/skills"
	"insistanan/api-proxy/internal/infra/config"
)

const gitCommandTimeout = 90 * time.Second

var errOriginRemoteMismatch = errors.New("仓库 origin 地址与设置中的仓库地址不一致，已停止操作且未修改 origin；请将设置改为当前仓库地址，或确认换仓库后手动修改 origin")

// ExtensionsGitAPI 为项目 Skills 目录提供显式的 Git 状态查询、初始化、克隆、拉取与推送接口。
// 与 PUT /api/settings 解耦：配置保存在离线时始终可用，Git 网络同步由用户显式触发。
type ExtensionsGitAPI struct {
	cfgManager *config.ConfigManager
	skillsAPI  *clients.SkillsAPI
}

// NewExtensionsGitAPI 创建扩展目录 Git 同步处理器。
func NewExtensionsGitAPI(cfgManager *config.ConfigManager, skillsAPI *clients.SkillsAPI) *ExtensionsGitAPI {
	return &ExtensionsGitAPI{
		cfgManager: cfgManager,
		skillsAPI:  skillsAPI,
	}
}

// ExtensionsGitStatus 描述当前项目 Skills 目录的 Git 仓库状态。
type ExtensionsGitStatus struct {
	Migration      *extensionfiles.MigrationState `json:"migration,omitempty"`
	ExportFiles    []string                       `json:"exportFiles,omitempty"`
	ExportExcluded []exportExclusion              `json:"exportExcluded,omitempty"`
	ExportRevision string                         `json:"exportRevision,omitempty"`
	ExportError    string                         `json:"exportError,omitempty"`
	GitAvailable   bool                           `json:"gitAvailable"`
	SkillsDir      string                         `json:"skillsDir"`
	RepoURL        string                         `json:"repoUrl"`
	DirExists      bool                           `json:"dirExists"`
	IsGitRepo      bool                           `json:"isGitRepo"`
	Branch         string                         `json:"branch,omitempty"`
	RemoteURL      string                         `json:"remoteUrl,omitempty"`
	Dirty          bool                           `json:"dirty"`
	ChangedFiles   []string                       `json:"changedFiles,omitempty"`
	ChangeGroups   []gitChangeGroup               `json:"changeGroups,omitempty"`
	Ahead          int                            `json:"ahead"`
	Behind         int                            `json:"behind"`
	HasCommits     bool                           `json:"hasCommits"`
	Error          string                         `json:"error,omitempty"`
}

type extensionsGitSyncResponse struct {
	Status       ExtensionsGitStatus `json:"status"`
	Message      string              `json:"message,omitempty"`
	SkillsReport *skills.SyncReport  `json:"skillsReport,omitempty"`
}

// Status 返回当前项目 Skills 目录的 Git 仓库状态。
func (api *ExtensionsGitAPI) Status() gin.HandlerFunc {
	return func(c *gin.Context) {
		var status ExtensionsGitStatus
		err := adminshared.WithSkillsLock(api.skillsAPI, func() error {
			var inspectErr error
			status, inspectErr = api.inspectStatus(c.Request.Context())
			return inspectErr
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, status)
	}
}

// Init 在项目 Skills 目录初始化独立的 Git 仓库，并按需配置 origin 远程地址。
func (api *ExtensionsGitAPI) Init() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestedURL, ok := readGitRepoURL(c)
		if !ok || !requireGit(c) {
			return
		}

		var status ExtensionsGitStatus
		var completed []string
		err := adminshared.WithSkillsLock(api.skillsAPI, func() error {
			settings := api.cfgManager.GetSettings().Extensions
			repoURL := requestedURL
			if repoURL == "" {
				repoURL = settings.SkillsRepoURL
			}
			if err := config.ValidateGitRepoURL(repoURL); err != nil {
				return err
			}
			skillsDir, err := config.ResolveSkillsDir(settings.SkillsDir)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(skillsDir, 0700); err != nil {
				return fmt.Errorf("创建 Skills 目录失败: %w", err)
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), gitCommandTimeout)
			defer cancel()

			repo, err := isStandaloneGitRepo(ctx, skillsDir)
			if err != nil {
				return err
			}
			if !repo {
				if _, err := runGit(ctx, skillsDir, "init"); err != nil {
					return fmt.Errorf("初始化 Git 仓库失败: %w", err)
				}
				completed = append(completed, "repository_created")
			}
			if repoURL != "" {
				if err := ensureOriginRemote(ctx, skillsDir, repoURL); err != nil {
					return err
				}
			}
			if err := ensureGitignore(skillsDir); err != nil {
				return err
			}
			completed = append(completed, "init")
			status, err = api.inspectStatusFor(ctx, settings)
			return err
		})
		if err != nil {
			httpCode := http.StatusInternalServerError
			if config.IsConfigError(err) {
				httpCode = http.StatusBadRequest
			}
			if errors.Is(err, errOriginRemoteMismatch) {
				httpCode = http.StatusConflict
			}
			writeGitOperationError(c, httpCode, err, completed)
			return
		}
		c.JSON(http.StatusOK, extensionsGitSyncResponse{Status: status, Message: "Git 仓库已就绪"})
	}
}

// Clone 将远程仓库克隆到空的项目 Skills 目录，并按启用清单分发 Skills。
func (api *ExtensionsGitAPI) Clone() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestedURL, ok := readGitRepoURL(c)
		if !ok || !requireGit(c) {
			return
		}

		httpCode := http.StatusInternalServerError
		var status ExtensionsGitStatus
		var completed []string
		err := adminshared.WithSkillsLock(api.skillsAPI, func() error {
			settings := api.cfgManager.GetSettings().Extensions
			repoURL := requestedURL
			if repoURL == "" {
				repoURL = settings.SkillsRepoURL
			}
			if repoURL == "" {
				httpCode = http.StatusBadRequest
				return errors.New("请先配置 Git 仓库地址")
			}
			if err := config.ValidateGitRepoURL(repoURL); err != nil {
				httpCode = http.StatusBadRequest
				return err
			}
			skillsDir, err := config.ResolveSkillsDir(settings.SkillsDir)
			if err != nil {
				httpCode = http.StatusBadRequest
				return err
			}
			if info, statErr := os.Stat(skillsDir); statErr == nil {
				if !info.IsDir() {
					httpCode = http.StatusBadRequest
					return errors.New("当前 Skills 路径不是目录")
				}
				entries, readErr := os.ReadDir(skillsDir)
				if readErr != nil {
					return fmt.Errorf("检查 Skills 目录失败: %w", readErr)
				}
				if len(entries) > 0 {
					httpCode = http.StatusBadRequest
					return errors.New("当前 Skills 目录非空，请先切换到一个空目录或清空后再克隆")
				}
			} else if !errors.Is(statErr, fs.ErrNotExist) {
				return fmt.Errorf("检查 Skills 目录失败: %w", statErr)
			}

			if err := os.MkdirAll(filepath.Dir(skillsDir), 0700); err != nil {
				return fmt.Errorf("创建父目录失败: %w", err)
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), gitCommandTimeout)
			defer cancel()
			// 明确指定目标根目录，等价于在空目录内 clone 到 .，不追加远程仓库名。
			if _, err := runGit(ctx, filepath.Dir(skillsDir), "clone", "--", repoURL, skillsDir); err != nil {
				return fmt.Errorf("克隆远程仓库失败: %w", err)
			}
			completed = append(completed, "clone")
			status, err = api.inspectStatusFor(ctx, settings)
			return err
		})
		if err != nil {
			writeGitOperationError(c, httpCode, err, completed)
			return
		}

		c.JSON(http.StatusOK, api.syncAgentsAfterUpdate(status, "克隆完成，Agent 同步结果见详情"))
	}
}

// Pull 从远程仓库快进拉取最新 Skills，并立即同步到各 Agent。
func (api *ExtensionsGitAPI) Pull() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requireGit(c) {
			return
		}
		httpCode := http.StatusInternalServerError
		var status ExtensionsGitStatus
		var completed []string
		err := adminshared.WithSkillsLock(api.skillsAPI, func() error {
			settings := api.cfgManager.GetSettings().Extensions
			skillsDir, err := config.ResolveSkillsDir(settings.SkillsDir)
			if err != nil {
				httpCode = http.StatusBadRequest
				return err
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), gitCommandTimeout)
			defer cancel()

			if code, err := checkSyncRepository(ctx, skillsDir, settings.SkillsRepoURL); err != nil {
				httpCode = code
				return err
			}
			porcelain, err := runGit(ctx, skillsDir, "status", "--porcelain=v1")
			if err != nil {
				return fmt.Errorf("检查 Git 状态失败: %w", err)
			}
			if strings.TrimSpace(porcelain) != "" {
				httpCode = http.StatusConflict
				return errors.New("Skills 目录存在未提交的本地变更，请先在本地提交；若远程也有更新，合并历史后再推送")
			}
			ignoredMCP, err := runGit(ctx, skillsDir, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--", repositoryMCPFile)
			if err != nil {
				return fmt.Errorf("检查本地 MCP 文件状态失败: %w", err)
			}
			if strings.Contains("\x00"+ignoredMCP, "\x00"+repositoryMCPFile+"\x00") {
				httpCode = http.StatusConflict
				return errors.New("本地有被旧 Git 忽略规则排除的 mcp.json，请先纳入版本记录，避免拉取覆盖")
			}
			if _, err := runGit(ctx, skillsDir, "pull", "--ff-only"); err != nil {
				return fmt.Errorf("Git 快进拉取失败，请检查上游分支；若历史已分叉，在仓库目录手动合并并解决冲突后再推送: %w", err)
			}
			completed = append(completed, "pull")
			status, err = api.inspectStatusFor(ctx, settings)
			return err
		})
		if err != nil {
			writeGitOperationError(c, httpCode, err, completed)
			return
		}

		c.JSON(http.StatusOK, api.syncAgentsAfterUpdate(status, "已拉取更新，Agent 同步结果见详情"))
	}
}

// Push 自动提交项目 Skills 目录的变更并推送到远程仓库。
func (api *ExtensionsGitAPI) Push() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Message        string `json:"message"`
			ExportRevision string `json:"exportRevision"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Git 推送请求无效"})
			return
		}
		commitMsg := strings.TrimSpace(req.Message)
		if commitMsg == "" {
			commitMsg = "chore: sync shareable skills"
		}
		if !requireGit(c) {
			return
		}

		httpCode := http.StatusInternalServerError
		var status ExtensionsGitStatus
		var completed []string
		message := "已推送到远程仓库"

		err := adminshared.WithSkillsLock(api.skillsAPI, func() error {
			settings := api.cfgManager.GetSettings().Extensions
			skillsDir, err := config.ResolveSkillsDir(settings.SkillsDir)
			if err != nil {
				httpCode = http.StatusBadRequest
				return err
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), gitCommandTimeout)
			defer cancel()

			if code, err := checkSyncRepository(ctx, skillsDir, settings.SkillsRepoURL); err != nil {
				httpCode = code
				return err
			}
			if _, err := runGit(ctx, skillsDir, "remote", "get-url", "origin"); err != nil {
				httpCode = http.StatusBadRequest
				return errors.New("未配置 Git 远程仓库地址，请先在设置中填写仓库地址")
			}
			unmerged, err := runGit(ctx, skillsDir, "diff", "--name-only", "--diff-filter=U")
			if err != nil {
				return fmt.Errorf("检查 Git 合并冲突失败: %w", err)
			}
			if strings.TrimSpace(unmerged) != "" {
				httpCode = http.StatusConflict
				return errors.New("仓库仍有未解决的合并冲突，请编辑冲突文件、移除冲突标记并逐个暂存，完成合并提交后再推送")
			}
			// 推送前获取真实远程状态，避免旧引用把远程领先误判为“无需推送”。
			// 在自动暂存、提交之前拒绝远程领先，保留用户的工作区与提交边界。
			if _, err := runGit(ctx, skillsDir, "fetch", "origin"); err != nil {
				return fmt.Errorf("获取远程仓库状态失败: %w", err)
			}
			branch, err := currentGitBranch(ctx, skillsDir)
			if err != nil {
				return err
			}
			remoteRef := "refs/remotes/origin/" + branch
			remoteBranch, err := runGit(ctx, skillsDir, "for-each-ref", "--format=%(refname)", remoteRef)
			if err != nil {
				return fmt.Errorf("检查远程分支失败: %w", err)
			}
			if strings.TrimSpace(remoteBranch) == remoteRef {
				if _, err := runGit(ctx, skillsDir, "rev-parse", "--verify", "HEAD"); err != nil {
					httpCode = http.StatusConflict
					return errors.New("远程分支已有提交，本地尚无提交；请从远程克隆到空目录后导入本地 Skills")
				}
				behind, err := runGit(ctx, skillsDir, "rev-list", "--count", "HEAD.."+remoteRef)
				if err != nil {
					return fmt.Errorf("检查远程领先提交失败: %w", err)
				}
				if strings.TrimSpace(behind) != "0" {
					httpCode = http.StatusConflict
					return errors.New("远程分支有本地未包含的提交，本次未自动提交或推送。若本地无修改且历史未分叉，请先拉取；否则先本地提交，再手动合并远程分支、解决冲突后推送")
				}
			}

			plan, err := prepareExport(ctx, skillsDir)
			if err != nil {
				return err
			}
			if req.ExportRevision == "" || plan.Revision != req.ExportRevision {
				httpCode = http.StatusConflict
				return errors.New("导出文件范围或内容已变化，请刷新预览后推送")
			}
			if err := validateExportHistory(ctx, skillsDir); err != nil {
				return err
			}
			if err := stageExport(ctx, skillsDir, plan); err != nil {
				return err
			}
			completed = append(completed, "stage")
			currentPlan, err := prepareExport(ctx, skillsDir)
			if err != nil {
				return err
			}
			if currentPlan.Revision != plan.Revision {
				httpCode = http.StatusConflict
				return errors.New("暂存期间导出内容发生变化，请刷新预览后推送")
			}
			hasStaged, err := hasStagedChanges(ctx, skillsDir)
			if err != nil {
				return err
			}
			if hasStaged {
				commitArgs, err := gitCommitArgsWithFallbackAuthor(ctx, skillsDir, commitMsg)
				if err != nil {
					return err
				}
				if _, err := runGit(ctx, skillsDir, commitArgs...); err != nil {
					return fmt.Errorf("提交变更失败: %w", err)
				}
				completed = append(completed, "commit")
			}
			if _, err := runGit(ctx, skillsDir, "rev-parse", "--verify", "HEAD"); err != nil {
				httpCode = http.StatusBadRequest
				return errors.New("当前 Skills 目录为空，没有可推送的提交")
			}

			if err := validateExportHistory(ctx, skillsDir); err != nil {
				return err
			}
			shouldPush := true
			if strings.TrimSpace(remoteBranch) == remoteRef {
				ahead, err := runGit(ctx, skillsDir, "rev-list", "--count", remoteRef+"..HEAD")
				if err != nil {
					return fmt.Errorf("检查待推送提交失败: %w", err)
				}
				shouldPush = strings.TrimSpace(ahead) != "0"
			}
			if shouldPush {
				// 固定推送已检查的当前分支，避免 push.default / followTags 扩大导出范围。
				if _, err := runGit(ctx, skillsDir, "push", "--no-follow-tags", "-u", "origin", "HEAD:refs/heads/"+branch); err != nil {
					return fmt.Errorf("推送到远程仓库失败，本地提交已保留；请核对远程状态后重试: %w", err)
				}
			} else {
				message = "已是最新，无需推送"
			}
			completed = append(completed, "push")
			status, err = api.inspectStatusFor(ctx, settings)
			return err
		})
		if err != nil {
			writeGitOperationError(c, httpCode, err, completed)
			return
		}
		c.JSON(http.StatusOK, extensionsGitSyncResponse{Status: status, Message: message})
	}
}

func readGitRepoURL(c *gin.Context) (string, bool) {
	var req struct {
		RepoURL string `json:"repoUrl"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Git 请求参数"})
		return "", false
	}
	return strings.TrimSpace(req.RepoURL), true
}

func requireGit(c *gin.Context) bool {
	if _, err := exec.LookPath("git"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "未检测到 git 命令，请先安装 Git"})
		return false
	}
	return true
}

func checkSyncRepository(ctx context.Context, dir, repoURL string) (int, error) {
	repo, err := isStandaloneGitRepo(ctx, dir)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if !repo {
		return http.StatusBadRequest, errors.New("当前 Skills 目录尚未初始化 Git 仓库")
	}
	if repoURL == "" {
		return http.StatusOK, nil
	}
	if err := ensureOriginRemote(ctx, dir, repoURL); err != nil {
		if errors.Is(err, errOriginRemoteMismatch) {
			return http.StatusConflict, err
		}
		return http.StatusInternalServerError, err
	}
	return http.StatusOK, nil
}

func (api *ExtensionsGitAPI) syncAgentsAfterUpdate(status ExtensionsGitStatus, message string) extensionsGitSyncResponse {
	result := extensionsGitSyncResponse{Status: status, Message: message}
	if api.skillsAPI != nil {
		report, err := api.skillsAPI.SyncOnStartup(status.SkillsDir)
		if err != nil {
			report = skills.SyncReport{Errors: []string{err.Error()}}
		}
		result.SkillsReport = &report
	}
	return result
}

func (api *ExtensionsGitAPI) inspectStatus(ctx context.Context) (ExtensionsGitStatus, error) {
	return api.inspectStatusFor(ctx, api.cfgManager.GetSettings().Extensions)
}

func (api *ExtensionsGitAPI) inspectStatusFor(ctx context.Context, settings config.ExtensionsSettings) (ExtensionsGitStatus, error) {
	skillsDir, err := config.ResolveSkillsDir(settings.SkillsDir)
	if err != nil {
		return ExtensionsGitStatus{}, err
	}
	_, lookErr := exec.LookPath("git")
	status := ExtensionsGitStatus{
		GitAvailable: lookErr == nil,
		SkillsDir:    skillsDir,
		RepoURL:      settings.SkillsRepoURL,
	}
	status.Migration, err = extensionfiles.MigrationStatus(skillsDir)
	if err != nil {
		return status, err
	}
	if info, statErr := os.Stat(skillsDir); statErr == nil {
		if !info.IsDir() {
			return status, fmt.Errorf("Skills 路径不是目录")
		}
		status.DirExists = true
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return status, fmt.Errorf("读取 Skills 目录失败: %w", statErr)
	}
	if !status.GitAvailable || !status.DirExists {
		return status, nil
	}
	repo, err := isStandaloneGitRepo(ctx, skillsDir)
	if err != nil {
		return status, err
	}
	if !repo {
		return status, nil
	}
	status.IsGitRepo = true
	var ignoredMCP bool
	if plan, err := prepareExport(ctx, skillsDir); err != nil {
		status.ExportError = err.Error()
	} else {
		status.ExportFiles, status.ExportRevision = plan.Files, plan.Revision
		status.ExportExcluded = plan.Excluded
		ignoredMCP = plan.IgnoredMCP
	}

	remotes, err := runGit(ctx, skillsDir, "remote")
	if err != nil {
		return status, err
	}
	for _, remote := range strings.Fields(remotes) {
		if remote == "origin" {
			remoteURL, err := runGit(ctx, skillsDir, "remote", "get-url", "origin")
			if err != nil {
				return status, err
			}
			status.RemoteURL = strings.TrimSpace(remoteURL)
		}
	}
	status.Branch, err = currentGitBranch(ctx, skillsDir)
	if err != nil {
		return status, err
	}
	_, err = runGit(ctx, skillsDir, "rev-parse", "--verify", "--quiet", "HEAD")
	status.HasCommits = err == nil
	if err != nil && !gitExitCode(err, 1) {
		return status, err
	}
	porcelain, err := runGit(ctx, skillsDir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return status, err
	}
	if ignoredMCP {
		porcelain += "?? " + repositoryMCPFile + "\x00"
	}
	status.ChangeGroups, status.ChangedFiles, err = groupGitChanges(porcelain, status.ExportFiles)
	if err != nil {
		return status, err
	}
	status.Dirty = len(status.ChangedFiles) > 0
	if status.HasCommits && status.Branch != "HEAD" {
		upstream, err := runGit(ctx, skillsDir, "for-each-ref", "--format=%(upstream)", "refs/heads/"+status.Branch)
		if err != nil {
			return status, err
		}
		if strings.TrimSpace(upstream) != "" {
			counts, err := runGit(ctx, skillsDir, "rev-list", "--left-right", "--count", "HEAD...@{upstream}")
			if err != nil {
				return status, err
			}
			fields := strings.Fields(counts)
			if len(fields) != 2 {
				return status, fmt.Errorf("Git 提交计数格式无效")
			}
			status.Ahead, err = strconv.Atoi(fields[0])
			if err != nil {
				return status, fmt.Errorf("读取领先提交数失败: %w", err)
			}
			status.Behind, err = strconv.Atoi(fields[1])
			if err != nil {
				return status, fmt.Errorf("读取落后提交数失败: %w", err)
			}
		}
	}
	return status, nil
}

// isStandaloneGitRepo 确认 skillsDir 自身是独立 Git 仓库根目录，避免向上继承到宿主工作区（如 api-proxy 自身）的 .git。
func isStandaloneGitRepo(ctx context.Context, skillsDir string) (bool, error) {
	if _, err := os.Stat(filepath.Join(skillsDir, ".git")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	top, err := runGit(ctx, skillsDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false, err
	}
	topClean := strings.TrimSpace(top)
	expectedClean := filepath.Clean(skillsDir)
	if resolved, err := filepath.EvalSymlinks(topClean); err == nil {
		topClean = resolved
	} else {
		return false, err
	}
	if resolved, err := filepath.EvalSymlinks(expectedClean); err == nil {
		expectedClean = resolved
	} else {
		return false, err
	}
	return config.SamePath(topClean, expectedClean), nil
}

func gitExitCode(err error, code int) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == code
}

func writeGitOperationError(c *gin.Context, status int, err error, completed []string) {
	message := err.Error()
	if len(completed) > 0 {
		message = "已完成 " + strings.Join(completed, "、") + "；后续步骤失败，请刷新核对后再操作：" + message
	}
	c.JSON(status, gin.H{"error": message, "completedStages": completed, "committed": len(completed) > 0})
}

func ensureGitignore(skillsDir string) error {
	path := filepath.Join(skillsDir, ".gitignore")
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("检查 .gitignore 失败: %w", err)
	}
	content := ".skill-stage-*\n.skill-old-*\n.skill-removed-*\n*.tmp\n/.state/\n/.metadata/\n**/.backups/\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		return fmt.Errorf("创建 .gitignore 失败: %w", err)
	}
	return nil
}

func ensureOriginRemote(ctx context.Context, skillsDir, repoURL string) error {
	repoURL = strings.TrimSpace(repoURL)
	existing, err := runGit(ctx, skillsDir, "remote", "get-url", "origin")
	if err != nil {
		if !gitExitCode(err, 2) {
			return err
		}
		if _, addErr := runGit(ctx, skillsDir, "remote", "add", "origin", "--", repoURL); addErr != nil {
			return fmt.Errorf("添加 origin 远程仓库失败: %w", addErr)
		}
		return nil
	}
	if !sameOriginRemote(strings.TrimSpace(existing), repoURL) {
		return errOriginRemoteMismatch
	}
	return nil
}

// GitHub 的 HTTPS 和 SSH 地址可指向同一个仓库；仍使用已有 origin 的协议和凭据。
func sameOriginRemote(left, right string) bool {
	if left == right {
		return true
	}
	githubRepo := func(raw string) string {
		if path, ok := strings.CutPrefix(raw, "git@github.com:"); ok {
			raw = "ssh://git@github.com/" + path
		}
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Host, "github.com") || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		switch {
		case u.Scheme == "https" && u.User == nil:
		case u.Scheme == "ssh" && u.User != nil && u.User.String() == "git":
		default:
			return ""
		}
		path := strings.TrimSuffix(strings.TrimPrefix(u.EscapedPath(), "/"), ".git")
		owner, repo, ok := strings.Cut(path, "/")
		if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
			return ""
		}
		return strings.ToLower(path)
	}
	repo := githubRepo(left)
	return repo != "" && repo == githubRepo(right)
}

func hasStagedChanges(ctx context.Context, skillsDir string) (bool, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", skillsDir, "diff", "--cached", "--quiet")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	err := cmd.Run()
	if err == nil {
		return false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("检查暂存变更失败: %w", err)
}

func gitCommitArgsWithFallbackAuthor(ctx context.Context, skillsDir, msg string) ([]string, error) {
	name, err := runGit(ctx, skillsDir, "config", "--get", "user.name")
	if err != nil && !gitExitCode(err, 1) {
		return nil, err
	}
	email, err := runGit(ctx, skillsDir, "config", "--get", "user.email")
	if err != nil && !gitExitCode(err, 1) {
		return nil, err
	}
	args := make([]string, 0, 7)
	if strings.TrimSpace(name) == "" {
		args = append(args, "-c", "user.name=api-proxy")
	}
	if strings.TrimSpace(email) == "" {
		args = append(args, "-c", "user.email=api-proxy@local")
	}
	args = append(args, "commit", "-m", msg)
	return args, nil
}

func currentGitBranch(ctx context.Context, skillsDir string) (string, error) {
	branch, err := runGit(ctx, skillsDir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err == nil && strings.TrimSpace(branch) != "" {
		return strings.TrimSpace(branch), nil
	}
	if err != nil && !gitExitCode(err, 1) {
		return "", err
	}
	branch, err = runGit(ctx, skillsDir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("获取当前分支失败: %w", err)
	}
	return strings.TrimSpace(branch), nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		if errText == "" {
			errText = err.Error()
		}
		return "", fmt.Errorf("%s: %w", errText, err)
	}
	return stdout.String(), nil
}
