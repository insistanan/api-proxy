package config

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

const (
	// MaxConfigImportBytes 限制上传配置归档的体积上限（32 MiB）。
	MaxConfigImportBytes     = 32 << 20
	maxConfigZipUncompressed = 64 << 20
	maxConfigZipFiles        = 32
)

// ConfigImportResult 描述一次在线配置导入的结果。
type ConfigImportResult struct {
	ImportedFiles []string `json:"importedFiles"`
}

// ExportConfigZip 打包当前生效的核心配置与拆分配置文件（config.json + settings/*.json）。
// 放行条目由 SQLite 独立存储时，不随导出归档泄露。
func (cm *ConfigManager) ExportConfigZip() ([]byte, error) {
	snapshot := cm.prepareExportSnapshot()
	coreData, err := marshalCoreConfig(snapshot)
	if err != nil {
		return nil, err
	}
	splitData, err := marshalAllSplitFiles(snapshot)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeEntry := func(name string, payload []byte) error {
		header := zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o600)
		w, err := zw.CreateHeader(&header)
		if err != nil {
			return err
		}
		_, err = w.Write(payload)
		return err
	}
	if err := writeEntry("config.json", coreData); err != nil {
		return nil, err
	}
	for _, name := range splitFileNames {
		if err := writeEntry(settingsSubdirName+"/"+name, splitData[name]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ImportConfigArchive 在线校验并替换运行中的配置（支持新版 .zip 归档与旧版单文件 config.json）。
// 仅在全部解码与校验通过后写入磁盘并发布新快照；失败时不改动当前运行配置。
func (cm *ConfigManager) ImportConfigArchive(raw []byte) (ConfigImportResult, error) {
	if len(raw) == 0 {
		return ConfigImportResult{}, proxyConfigErrorf("上传的配置文件为空")
	}
	if len(raw) > MaxConfigImportBytes {
		return ConfigImportResult{}, proxyConfigErrorf("上传的配置文件超过 %d MiB 上限", MaxConfigImportBytes>>20)
	}
	mainJSON, splitFiles, importedFiles, err := parseImportArchive(raw)
	if err != nil {
		return ConfigImportResult{}, err
	}

	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate, _, _, err := cm.prepareCandidateWithSplit(mainJSON, splitFiles, false)
	if err != nil {
		return ConfigImportResult{}, err
	}
	if cm.historicalKeysReady && cm.historicalKeyStore != nil && !candidate.HistoricalKeysPending {
		needsSync := false
		if mergeErr := cm.mergeHistoricalKeysLocked(&candidate, &needsSync); mergeErr != nil {
			return ConfigImportResult{}, fmt.Errorf("读取历史 Key 失败，未导入配置: %w", mergeErr)
		}
		candidate.HistoricalKeysPending = needsSync
	}
	var stored *AllowlistEntrySnapshot
	if cm.allowlistReady && cm.allowlistStore != nil {
		previous, _, mergeErr := cm.mergeAllowlistLocked(&candidate)
		if mergeErr != nil {
			return ConfigImportResult{}, mergeErr
		}
		stored = &previous
	}
	if err := cm.saveConfigRevisionWithOptionsLocked(candidate, cm.persistedDigest, cm.splitPersistedDigest, stored, true); err != nil {
		return ConfigImportResult{ImportedFiles: importedFiles}, err
	}
	return ConfigImportResult{ImportedFiles: importedFiles}, nil
}

func parseImportArchive(raw []byte) ([]byte, map[string][]byte, []string, error) {
	if !bytes.HasPrefix(raw, []byte("PK")) {
		return raw, nil, []string{"config.json"}, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, nil, nil, proxyConfigErrorf("无法解压配置归档: %v", err)
	}
	if len(zr.File) > maxConfigZipFiles {
		return nil, nil, nil, proxyConfigErrorf("配置归档包含过多文件（最多 %d 个）", maxConfigZipFiles)
	}

	entries, err := extractSafeZipFiles(zr)
	if err != nil {
		return nil, nil, nil, err
	}
	entries = stripSingleWrapperDir(entries)

	mainJSON, ok := entries["config.json"]
	if !ok {
		return nil, nil, nil, proxyConfigErrorf("配置归档缺少 config.json")
	}
	splitFiles := make(map[string][]byte, len(splitFileNames))
	imported := []string{"config.json"}
	for name, content := range entries {
		if name == "config.json" {
			continue
		}
		splitName, isSettings := strings.CutPrefix(name, settingsSubdirName+"/")
		if !isSettings || !slices.Contains(splitFileNames, splitName) {
			return nil, nil, nil, proxyConfigErrorf("配置归档包含未受支持的文件: %s", name)
		}
		splitFiles[splitName] = content
		imported = append(imported, name)
	}
	slices.Sort(imported[1:])
	return mainJSON, splitFiles, imported, nil
}

func extractSafeZipFiles(zr *zip.Reader) (map[string][]byte, error) {
	entries := make(map[string][]byte, len(zr.File))
	seenLower := make(map[string]struct{}, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		name := f.Name
		if strings.HasPrefix(name, "__MACOSX/") || strings.HasSuffix(name, "/") {
			continue
		}
		if strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || path.IsAbs(name) {
			return nil, proxyConfigErrorf("配置归档包含非法路径: %s", name)
		}
		cleaned := path.Clean(name)
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
			return nil, proxyConfigErrorf("配置归档包含非法路径: %s", name)
		}
		if !f.Mode().IsRegular() {
			return nil, proxyConfigErrorf("配置归档不支持符号链接或特殊文件: %s", name)
		}
		if f.UncompressedSize64 > maxConfigZipUncompressed || total+f.UncompressedSize64 > maxConfigZipUncompressed {
			return nil, proxyConfigErrorf("配置归档解压后超过 %d MiB 上限", maxConfigZipUncompressed>>20)
		}
		lower := strings.ToLower(cleaned)
		if _, dup := seenLower[lower]; dup {
			return nil, proxyConfigErrorf("配置归档包含重复文件: %s", cleaned)
		}
		seenLower[lower] = struct{}{}

		rc, err := f.Open()
		if err != nil {
			return nil, proxyConfigErrorf("读取归档条目 %s 失败: %v", cleaned, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, int64(f.UncompressedSize64)+1))
		closeErr := rc.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return nil, proxyConfigErrorf("读取归档条目 %s 失败: %v", cleaned, err)
		}
		if uint64(len(data)) != f.UncompressedSize64 {
			return nil, proxyConfigErrorf("归档条目 %s 大小不匹配", cleaned)
		}
		total += uint64(len(data))
		entries[cleaned] = data
	}
	return entries, nil
}

// stripSingleWrapperDir 兼容用户解压后再把整个文件夹重新打包的情况（仅在全部文件共享同一顶层目录且根目录无 config.json 时剥离）。
func stripSingleWrapperDir(entries map[string][]byte) map[string][]byte {
	if _, hasRoot := entries["config.json"]; hasRoot || len(entries) == 0 {
		return entries
	}
	var prefix string
	for name := range entries {
		head, _, hasSlash := strings.Cut(name, "/")
		if !hasSlash || head == "" {
			return entries
		}
		if prefix == "" {
			prefix = head + "/"
		} else if !strings.HasPrefix(name, prefix) {
			return entries
		}
	}
	stripped := make(map[string][]byte, len(entries))
	for name, data := range entries {
		stripped[strings.TrimPrefix(name, prefix)] = data
	}
	return stripped
}
