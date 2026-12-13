package clients

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	pathpkg "path"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/httpclient"
)

func remoteSkillArchiveURL(owner, repository, commit string) string {
	return strings.TrimSuffix(githubCodeloadEndpoint, "/") + "/" + escapeURLPath(owner) + "/" + escapeURLPath(repository) + "/tar.gz/" + escapeURLPath(commit)
}

// downloadRemoteSkillArchive 下载 GitHub 仓库归档并只提取 Skill 需要的文件。
// 网络错误、5xx 与 429 会重试；4xx 直接失败。
func downloadRemoteSkillArchive(ctx context.Context, endpoint string, wanted map[string]string) (map[string][]byte, error) {
	var files map[string][]byte
	err := retryRemoteSkillRequest(ctx, remoteSkillDownloadAttempts, retryableRemoteSkillError, "下载 GitHub 归档失败（已重试 %d 次）: %w", func() error {
		var err error
		files, err = downloadRemoteSkillArchiveOnce(ctx, endpoint, wanted)
		return err
	})
	return files, err
}

func downloadRemoteSkillArchiveOnce(ctx context.Context, endpoint string, wanted map[string]string) (map[string][]byte, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, remoteSkillArchiveTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "api-proxy-skill-manager")
	response, err := remoteSkillHTTPClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &remoteHTTPStatusError{StatusCode: response.StatusCode}
	}

	counter := &countingReader{reader: response.Body}
	files, err := extractRemoteSkillArchive(io.LimitReader(counter, maxRemoteArchiveBytes+1), wanted)
	if counter.read > maxRemoteArchiveBytes {
		return nil, fmt.Errorf("GitHub 仓库归档超过 %d MB", maxRemoteArchiveBytes/(1<<20))
	}
	if err != nil {
		return nil, err
	}
	return files, nil
}

// extractRemoteSkillArchive 从 GitHub 归档中提取 wanted 指定的文件。
// wanted 的键是仓库内路径，值是相对 Skill 根目录的路径；归档顶层目录会被剥离。
func extractRemoteSkillArchive(reader io.Reader, wanted map[string]string) (map[string][]byte, error) {
	gzipReader, err := gzip.NewReader(reader)
	if err != nil {
		return nil, fmt.Errorf("归档不是有效的 gzip: %w", err)
	}
	defer gzipReader.Close()

	files := make(map[string][]byte, len(wanted))
	var totalSize int64
	expanded := &countingReader{reader: gzipReader}
	tarReader := tar.NewReader(io.LimitReader(expanded, maxRemoteArchiveExpandedBytes+1))
	for {
		header, err := tarReader.Next()
		if expanded.read > maxRemoteArchiveExpandedBytes {
			return nil, errors.New("远程归档展开后超过 512 MB")
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("读取归档失败: %w", err)
		}
		repositoryPath, ok := archiveRepositoryPath(header.Name)
		if !ok {
			continue
		}
		relative, needed := wanted[repositoryPath]
		if !needed {
			continue
		}
		if _, exists := files[relative]; exists {
			return nil, fmt.Errorf("归档中存在重复文件: %s", relative)
		}

		var content []byte
		switch header.Typeflag {
		case tar.TypeReg:
			if header.Size > maxRemoteSkillFileBytes {
				return nil, fmt.Errorf("远程 Skill 文件过大: %s", relative)
			}
			content, err = httpclient.ReadLimitedBody(tarReader, header.Size, maxRemoteSkillFileBytes)
			if err != nil {
				return nil, fmt.Errorf("读取归档文件 %s 失败: %w", relative, err)
			}
		case tar.TypeSymlink:
			return nil, fmt.Errorf("远程 Skill 不支持符号链接: %s", relative)
		default:
			return nil, fmt.Errorf("远程 Skill 包含不支持的文件类型: %s", relative)
		}
		totalSize += int64(len(content))
		if totalSize > maxRemoteSkillTotalBytes {
			return nil, fmt.Errorf("远程 Skill 总大小超过 %d MB", maxRemoteSkillTotalBytes/(1<<20))
		}
		files[relative] = content
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(expanded, maxRemoteArchiveExpandedBytes-expanded.read+1)); err != nil {
		return nil, fmt.Errorf("校验归档尾部失败: %w", err)
	}
	if expanded.read > maxRemoteArchiveExpandedBytes {
		return nil, errors.New("远程归档展开后超过 512 MB")
	}

	missing := make([]string, 0)
	for _, relative := range wanted {
		if _, exists := files[relative]; !exists {
			missing = append(missing, relative)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("GitHub 归档缺少文件: %s", strings.Join(missing, ", "))
	}
	return files, nil
}

// archiveRepositoryPath 剥离 GitHub 归档的顶层目录（{repo}-{sha}/），返回仓库内路径。
func archiveRepositoryPath(name string) (string, bool) {
	cleaned := pathpkg.Clean(strings.ReplaceAll(name, "\\", "/"))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	parts := strings.SplitN(cleaned, "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

type remoteHTTPStatusError struct {
	StatusCode int
	Message    string
}

func (e *remoteHTTPStatusError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

func retryableRemoteSkillError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var statusErr *remoteHTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusTooManyRequests || statusErr.StatusCode >= 500
	}
	var networkErr net.Error
	return errors.As(err, &networkErr)
}

type countingReader struct {
	reader io.Reader
	read   int64
}

func (r *countingReader) Read(buffer []byte) (int, error) {
	count, err := r.reader.Read(buffer)
	r.read += int64(count)
	return count, err
}

func fetchJSON(ctx context.Context, endpoint string, maxBytes int64, target interface{}) error {
	return fetchJSONWithRetry(ctx, endpoint, maxBytes, target, remoteSkillAPITimeout, 1)
}

// fetchJSONWithRetry 发起 JSON GET 请求；网络错误、超时、429 与 5xx 按指数退避重试。
func fetchJSONWithRetry(ctx context.Context, endpoint string, maxBytes int64, target interface{}, timeout time.Duration, attempts int) error {
	return retryRemoteSkillRequest(ctx, attempts, retryableJSONRequestError, "请求失败（已尝试 %d 次）: %w", func() error {
		return fetchJSONOnce(ctx, endpoint, maxBytes, target, timeout)
	})
}

func retryRemoteSkillRequest(ctx context.Context, attempts int, retryable func(error) bool, exhausted string, request func() error) error {
	attempts = max(attempts, 1)
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		lastErr = request()
		if lastErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retryable(lastErr) || attempt == attempts {
			break
		}
		delay := remoteSkillRetryBaseDelay * time.Duration(1<<(attempt-1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	if attempts > 1 && retryable(lastErr) {
		return fmt.Errorf(exhausted, attempts, lastErr)
	}
	return lastErr
}

func fetchJSONOnce(ctx context.Context, endpoint string, maxBytes int64, target interface{}, timeout time.Duration) error {
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "api-proxy-skill-manager")
	response, err := remoteSkillHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := httpclient.ReadLimitedBody(response.Body, response.ContentLength, maxBytes)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var detail struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &detail); err != nil {
			detail.Message = ""
		}
		return &remoteHTTPStatusError{StatusCode: response.StatusCode, Message: strings.TrimSpace(detail.Message)}
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("响应格式无效: %w", err)
	}
	return nil
}

// retryableJSONRequestError 只重试可能瞬时恢复的失败，响应格式错误不重试。
func retryableJSONRequestError(err error) bool {
	var statusErr *remoteHTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusTooManyRequests || statusErr.StatusCode >= 500
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}

func skillsSearchErrorMessage(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "skills.sh 响应超时，请稍后重试"
	}
	if errors.Is(err, context.Canceled) {
		return "skills.sh 搜索已取消"
	}
	return fmt.Sprintf("skills.sh 搜索失败: %v", err)
}

func escapeURLPath(value string) string {
	parts := strings.Split(strings.Trim(value, "/"), "/")
	for index, part := range parts {
		parts[index] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}
