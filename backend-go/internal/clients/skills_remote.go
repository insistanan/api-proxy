package clients

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/clients/skills"
)

const (
	skillsSearchEndpoint        = "https://skills.sh/api/search"
	githubAPIEndpoint           = "https://api.github.com"
	githubCodeloadEndpoint      = "https://codeload.github.com"
	remoteSkillAPITimeout       = 30 * time.Second
	remoteSkillArchiveTimeout   = 120 * time.Second
	remoteSkillDownloadAttempts = 3
	// skills.sh 实测响应 10~25 秒且偶发 TLS 中断，30 秒单次超时过紧。
	skillsSearchTimeout           = 45 * time.Second
	skillsSearchAttempts          = 2
	maxSkillSearchResponse        = 2 << 20
	maxGitHubTreeResponse         = 12 << 20
	maxRemoteArchiveBytes         = 128 << 20
	maxRemoteArchiveExpandedBytes = 512 << 20
	maxRemoteSkillFiles           = 128
	maxRemoteSkillTotalBytes      = 20 << 20
	maxRemoteSkillFileBytes       = 5 << 20
)

var (
	githubSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	commitSHAPattern     = regexp.MustCompile(`^[0-9a-fA-F]{40,64}$`)
	// remoteSkillHTTPClient 复用连接池，超时由每次请求的 context 控制。
	remoteSkillHTTPClient = &http.Client{}
	// remoteSkillRetryBaseDelay 是归档下载重试的起始退避，测试可覆盖。
	remoteSkillRetryBaseDelay = 500 * time.Millisecond
)

type skillSearchResult struct {
	ID            string `json:"id"`
	SkillID       string `json:"skillId"`
	Name          string `json:"name"`
	Source        string `json:"source"`
	Installs      int64  `json:"installs"`
	RepositoryURL string `json:"repositoryUrl,omitempty"`
	SkillsURL     string `json:"skillsUrl,omitempty"`
}

type skillSearchAPIResponse struct {
	Query      string              `json:"query"`
	SearchType string              `json:"searchType"`
	Skills     []skillSearchResult `json:"skills"`
}

type RemoteSkillRequest struct {
	ID string `json:"id"`
}

type RemoteSkillInstallRequest struct {
	Commit  string   `json:"commit"`
	ID      string   `json:"id"`
	Targets []string `json:"targets"`
	Group   string   `json:"group,omitempty"`
}

type remoteSkillFileInfo struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type remoteSkillPreview struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Description     string                `json:"description"`
	Source          string                `json:"source"`
	RepositoryURL   string                `json:"repositoryUrl"`
	SkillURL        string                `json:"skillUrl"`
	Commit          string                `json:"commit"`
	License         string                `json:"license,omitempty"`
	Files           []remoteSkillFileInfo `json:"files"`
	ContainsScripts bool                  `json:"containsScripts"`
}

type remoteSkillPackage struct {
	remoteSkillPreview
	Origin skills.RemoteSource
	Modes  map[string]fs.FileMode
	Files  map[string][]byte
}

type githubRepositoryResponse struct {
	DefaultBranch string `json:"default_branch"`
	HTMLURL       string `json:"html_url"`
	License       *struct {
		Name   string `json:"name"`
		SPDXID string `json:"spdx_id"`
	} `json:"license"`
}

type githubCommitResponse struct {
	SHA string `json:"sha"`
}

type githubTreeResponse struct {
	Tree      []githubTreeEntry `json:"tree"`
	Truncated bool              `json:"truncated"`
}

type githubTreeEntry struct {
	SHA  string `json:"sha"`
	Mode string `json:"mode"`
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// remoteSkillFile 是 Skill 包内的文件及其相对 Skill 根目录的路径。
type remoteSkillFile struct {
	entry    githubTreeEntry
	relative string
}

// Search 对接 skills.sh 的公开搜索接口。搜索由后端发起，避免浏览器端的 CORS 和网络错误分散处理。
func (s *SkillsAPI) Search(ctx context.Context, query string) (any, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, operationFailure("invalid", "搜索关键词不能为空", "")
	}
	if utf8.RuneCountInString(query) > 100 {
		return nil, operationFailure("invalid", "搜索关键词不能超过 100 个字符", "")
	}

	endpoint := skillsSearchEndpoint + "?q=" + url.QueryEscape(query)
	var payload skillSearchAPIResponse
	if err := fetchJSONWithRetry(ctx, endpoint, maxSkillSearchResponse, &payload, skillsSearchTimeout, skillsSearchAttempts); err != nil {
		return nil, operationFailure("remote", skillsSearchErrorMessage(err), "")
	}
	for index := range payload.Skills {
		result := &payload.Skills[index]
		result.RepositoryURL, result.SkillsURL = remoteSkillLinks(result.ID, result.Source)
	}
	if payload.Skills == nil {
		payload.Skills = []skillSearchResult{}
	}
	return payload, nil
}

// InspectRemoteSkill 只下载并校验远程 Skill 的元数据和文件清单，不写入本机目录。
func (s *SkillsAPI) InspectRemote(ctx context.Context, req RemoteSkillRequest) (any, error) {
	pkg, err := s.loadRemoteSkill(ctx, req.ID)
	if err != nil {
		return nil, operationFailure("remote", fmt.Sprintf("读取远程 Skill 失败: %v", err), "")
	}
	return pkg.remoteSkillPreview, nil
}

// InstallRemoteSkill 从 GitHub 暂存并校验远程 Skill，然后安装到用户可写的目标目录。
func (s *SkillsAPI) InstallRemote(req RemoteSkillInstallRequest) (any, error) {
	group, err := skills.NormalizeGroupName(req.Group)
	if err != nil {
		return nil, operationFailure("invalid", err.Error(), "")
	}
	owner, repository, requestedPath, err := parseRemoteSkillID(req.ID)
	if err != nil || !commitSHAPattern.MatchString(req.Commit) {
		return nil, operationFailure("invalid", "安装需要有效的 Skill ID 和预览提交号", "")
	}
	pkg, cached := s.remoteCache.get(owner + "/" + repository + "/" + requestedPath)
	if !cached || pkg.Commit != req.Commit {
		return nil, operationFailure("conflict", "预览已过期或版本已变化，请重新预览后安装", "")
	}

	return s.withManagedLocations(func(opts skills.LocationOptions, locations map[string]skills.Location) (any, error) {
		targetLocations, err := skillTargetLocations(locations, req.Targets, "")
		if err != nil {
			return nil, err
		}
		if err := skills.InstallRemote(opts, targetLocations, pkg.Name, pkg.Files, pkg.Modes, pkg.Origin); err != nil {
			return nil, clientFileError(err)
		}
		if group != "" {
			// 安装时指定分组：保留已有备注，只写分组字段；失败不影响安装结果，但错误要暴露给前端。
			metadata, metaErr := skills.ReadGlobalMetadata(opts.ProjectDir, pkg.Name)
			if metaErr != nil {
				return nil, clientFileError(fmt.Errorf("安装完成，但读取 Skill 元数据失败: %w", metaErr))
			}
			metadata.Group = group
			metadata.UpdatedAt = time.Now().Format(time.RFC3339)
			if err := skills.WriteGlobalMetadata(opts.ProjectDir, pkg.Name, metadata); err != nil {
				return nil, clientFileError(fmt.Errorf("安装完成，但保存 Skill 分组失败: %w", err))
			}
		}
		return map[string]any{
			"success":       true,
			"name":          pkg.Name,
			"source":        pkg.Source,
			"repositoryUrl": pkg.RepositoryURL,
			"commit":        pkg.Commit,
		}, nil
	})
}

func remoteSkillLinks(id, source string) (string, string) {
	source = strings.TrimSpace(source)
	if source == "" {
		parts := strings.Split(strings.Trim(id, "/"), "/")
		if len(parts) >= 2 {
			source = parts[0] + "/" + parts[1]
		}
	}
	if source == "" {
		return "", "https://skills.sh/" + strings.Trim(id, "/")
	}
	return "https://github.com/" + source, "https://skills.sh/" + strings.Trim(id, "/")
}

// loadRemoteSkill 读取远程 Skill 并缓存完整文件包：预览与安装共用同一份
// 已固定 commit 的内容，避免重复下载，也避免两次请求之间仓库更新导致版本漂移。
func (s *SkillsAPI) loadRemoteSkill(ctx context.Context, id string) (*remoteSkillPackage, error) {
	owner, repository, requestedPath, err := parseRemoteSkillID(id)
	if err != nil {
		return nil, err
	}
	cacheKey := owner + "/" + repository + "/" + requestedPath
	if pkg, ok := s.remoteCache.get(cacheKey); ok {
		return pkg, nil
	}
	return s.remoteCache.load(ctx, cacheKey, func() (*remoteSkillPackage, error) {
		return loadRemoteSkillFromGitHub(ctx, owner, repository, requestedPath, strings.Trim(id, "/"))
	})
}

func loadRemoteSkillFromGitHub(ctx context.Context, owner, repository, requestedPath, id string) (*remoteSkillPackage, error) {
	repositoryInfo, commit, err := fetchRemoteSkillHead(ctx, owner, repository)
	if err != nil {
		return nil, err
	}
	tree, err := fetchRemoteSkillTree(ctx, owner, repository, commit)
	if err != nil {
		return nil, err
	}
	skillFile, _, err := findRemoteSkillFile(tree, requestedPath)
	if err != nil {
		return nil, err
	}
	return loadRemoteSkillAt(ctx, owner, repository, commit, skillFile, id, repositoryInfo, tree)
}

func fetchRemoteSkillHead(ctx context.Context, owner, repository string) (githubRepositoryResponse, string, error) {
	var repositoryInfo githubRepositoryResponse
	if err := fetchJSON(ctx, githubAPIPath("repos", owner, repository), maxSkillSearchResponse, &repositoryInfo); err != nil {
		return repositoryInfo, "", fmt.Errorf("读取 GitHub 仓库信息失败: %w", err)
	}
	branch := strings.TrimSpace(repositoryInfo.DefaultBranch)
	if branch == "" {
		return repositoryInfo, "", errors.New("GitHub 仓库没有默认分支")
	}

	// 先固定 commit，再用同一 commit 读取文件树和归档，保证预览内容与安装内容一致。
	var commitInfo githubCommitResponse
	if err := fetchJSON(ctx, githubAPIPath("repos", owner, repository, "commits", branch), maxSkillSearchResponse, &commitInfo); err != nil {
		return repositoryInfo, "", fmt.Errorf("读取 GitHub 提交信息失败: %w", err)
	}
	commit := strings.TrimSpace(commitInfo.SHA)
	if !commitSHAPattern.MatchString(commit) {
		return repositoryInfo, "", fmt.Errorf("GitHub 返回的提交哈希无效: %q", commit)
	}
	return repositoryInfo, commit, nil
}

func fetchRemoteSkillTree(ctx context.Context, owner, repository, commit string) ([]githubTreeEntry, error) {
	var tree githubTreeResponse
	if err := fetchJSON(ctx, githubAPIPath("repos", owner, repository, "git", "trees", commit)+"?recursive=1", maxGitHubTreeResponse, &tree); err != nil {
		return nil, fmt.Errorf("读取 GitHub 文件树失败: %w", err)
	}
	if tree.Truncated {
		return nil, errors.New("GitHub 文件树过大，无法安全定位 Skill；请直接上传 ZIP")
	}
	return tree.Tree, nil
}

func loadRemoteSkillAt(ctx context.Context, owner, repository, commit, skillFile, id string, repositoryInfo githubRepositoryResponse, tree []githubTreeEntry) (*remoteSkillPackage, error) {
	skillRoot := pathpkg.Dir(skillFile)
	fileEntries, versions, err := remoteSkillVersions(tree, skillFile)
	if err != nil {
		return nil, err
	}

	wanted := make(map[string]string, len(fileEntries))
	modes := make(map[string]fs.FileMode, len(fileEntries))
	for _, file := range fileEntries {
		switch file.entry.Mode {
		case "100755":
			modes[file.relative] = 0700
		case "100644":
			modes[file.relative] = 0600
		}
		wanted[file.entry.Path] = file.relative
	}

	// 一次下载仓库归档，只保留 Skill 子树内的文件；避免逐文件请求的累计延迟与单文件超时。
	files, err := downloadRemoteSkillArchive(ctx, remoteSkillArchiveURL(owner, repository, commit), wanted)
	if err != nil {
		return nil, err
	}

	fileInfo := make([]remoteSkillFileInfo, 0, len(files))
	containsScripts := false
	for relative, content := range files {
		fileInfo = append(fileInfo, remoteSkillFileInfo{Path: relative, Size: int64(len(content))})
		lower := strings.ToLower(relative)
		if strings.HasPrefix(lower, "scripts/") || strings.Contains(lower, "/scripts/") {
			containsScripts = true
		}
	}
	skillContent, exists := files["SKILL.md"]
	if !exists {
		return nil, errors.New("远程 Skill 缺少 SKILL.md")
	}
	name, description, err := skills.ParseFrontmatter(skillContent)
	if err != nil {
		return nil, fmt.Errorf("远程 SKILL.md 校验失败: %w", err)
	}
	repositoryURL := strings.TrimSpace(repositoryInfo.HTMLURL)
	if repositoryURL == "" {
		repositoryURL = "https://github.com/" + owner + "/" + repository
	}
	skillURL := remoteSkillTreeURL(repositoryURL, commit, skillRoot)
	license := ""
	if repositoryInfo.License != nil {
		license = strings.TrimSpace(repositoryInfo.License.SPDXID)
		if license == "" {
			license = strings.TrimSpace(repositoryInfo.License.Name)
		}
	}
	sort.Slice(fileInfo, func(i, j int) bool { return fileInfo[i].Path < fileInfo[j].Path })
	return &remoteSkillPackage{
		Origin: skills.RemoteSource{Repository: owner + "/" + repository, Path: skillFile, Commit: commit, Files: versions},
		Modes:  modes,
		Files:  files,
		remoteSkillPreview: remoteSkillPreview{
			ID: id, Name: name, Description: description, Source: owner + "/" + repository,
			RepositoryURL: repositoryURL, SkillURL: skillURL, Commit: commit, License: license,
			Files: fileInfo, ContainsScripts: containsScripts,
		},
	}, nil
}

func parseRemoteSkillID(raw string) (string, string, string, error) {
	value := strings.TrimSpace(raw)
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host != "skills.sh" {
			return "", "", "", errors.New("远程 Skill 只支持 skills.sh 的 Skill ID")
		}
		value = strings.Trim(parsed.Path, "/")
	}
	parts := strings.Split(value, "/")
	if len(parts) < 3 || !githubSegmentPattern.MatchString(parts[0]) || !githubSegmentPattern.MatchString(parts[1]) {
		return "", "", "", errors.New("远程 Skill ID 必须为 owner/repository/skill")
	}
	requestedPath := strings.Join(parts[2:], "/")
	if !validRemoteRelativePath(requestedPath) {
		return "", "", "", errors.New("远程 Skill 路径无效")
	}
	return parts[0], parts[1], requestedPath, nil
}

func findRemoteSkillFile(tree []githubTreeEntry, requestedPath string) (string, string, error) {
	requestedPath = strings.Trim(pathpkg.Clean(strings.ReplaceAll(requestedPath, "\\", "/")), "/")
	candidates := []string{requestedPath + "/SKILL.md", "skills/" + requestedPath + "/SKILL.md"}
	for _, candidate := range candidates {
		for _, entry := range tree {
			if entry.Type == "blob" && strings.EqualFold(entry.Path, candidate) {
				return entry.Path, pathpkg.Dir(entry.Path), nil
			}
		}
	}
	suffix := "/" + requestedPath + "/SKILL.md"
	lowerSuffix := strings.ToLower(suffix)
	matched := ""
	for _, entry := range tree {
		if entry.Type != "blob" || !strings.HasSuffix(strings.ToLower(entry.Path), lowerSuffix) {
			continue
		}
		if matched == "" || len(entry.Path) < len(matched) {
			matched = entry.Path
		}
	}
	if matched != "" {
		return matched, pathpkg.Dir(matched), nil
	}

	// skills.sh 的第三段是 Skill slug，不保证等于仓库内目录名。单技能仓库的
	// SKILL.md 可能位于根目录或任意目录（例如 skill/），此时全仓库只有一个
	// SKILL.md，可以无歧义地回退到它。
	skillFiles := make([]string, 0, 1)
	for _, entry := range tree {
		if entry.Type == "blob" && strings.EqualFold(pathpkg.Base(entry.Path), "SKILL.md") {
			skillFiles = append(skillFiles, entry.Path)
		}
	}
	if len(skillFiles) == 1 {
		return skillFiles[0], pathpkg.Dir(skillFiles[0]), nil
	}
	if len(skillFiles) > 1 {
		return "", "", fmt.Errorf("GitHub 仓库中存在多个 SKILL.md，无法确定 %s 对应的 Skill 目录；请直接上传 ZIP", requestedPath)
	}
	return "", "", fmt.Errorf("GitHub 仓库中找不到 %s/SKILL.md", requestedPath)
}

// collectRemoteSkillFiles 收集 Skill 包内的文件并计算相对 Skill 根目录的路径。
// 根目录用 "." 表示，此时仓库内所有 blob 都属于该 Skill；普通目录只收集其子树。
func collectRemoteSkillFiles(tree []githubTreeEntry, skillFile, skillRoot string) ([]remoteSkillFile, error) {
	prefix := ""
	if skillRoot != "" && skillRoot != "." {
		prefix = skillRoot + "/"
	}
	files := make([]remoteSkillFile, 0)
	for _, entry := range tree {
		if entry.Type != "blob" {
			continue
		}
		var relative string
		switch {
		case entry.Path == skillFile:
			relative = "SKILL.md"
		case prefix == "":
			relative = entry.Path
		case strings.HasPrefix(entry.Path, prefix):
			relative = strings.TrimPrefix(entry.Path, prefix)
		default:
			continue
		}
		if !validRemoteRelativePath(relative) {
			return nil, fmt.Errorf("远程 Skill 包含无效文件路径: %s", entry.Path)
		}
		files = append(files, remoteSkillFile{entry: entry, relative: relative})
	}
	return files, nil
}

// remoteSkillTreeURL 生成 Skill 在仓库中的目录链接。根目录 Skill 直接指向仓库树，
// 避免拼出 /tree/main/. 这类无效地址。
func remoteSkillTreeURL(repositoryURL, branch, skillRoot string) string {
	target := repositoryURL + "/tree/" + escapeURLPath(branch)
	if skillRoot == "" || skillRoot == "." {
		return target
	}
	return target + "/" + escapeURLPath(skillRoot)
}

func validRemoteRelativePath(value string) bool {
	if value == "" || strings.ContainsRune(value, '\x00') || strings.HasPrefix(value, "/") || strings.Contains(value, "\\") {
		return false
	}
	cleaned := pathpkg.Clean(value)
	return cleaned == value && cleaned != "." && cleaned != ".." && !strings.HasPrefix(cleaned, "../")
}

func githubAPIPath(parts ...string) string {
	result := strings.TrimSuffix(githubAPIEndpoint, "/")
	for _, part := range parts {
		result += "/" + url.PathEscape(part)
	}
	return result
}
