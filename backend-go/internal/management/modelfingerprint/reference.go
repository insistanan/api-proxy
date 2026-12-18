package modelfingerprint

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

const (
	referenceMaxAge        = 7 * 24 * time.Hour
	referenceRetryInterval = time.Hour
)

type cachedReference struct {
	*lmfpd.Detector
	digest string
}

func (d *cachedReference) DataSHA256() string { return d.digest }

// decodeAndCache 校验并加载数据；写缓存失败会让整轮检测失败，因为不持久化的刷新会在下次加载时重复下载。
func decodeAndCache(ctx context.Context, cachePath string, data []byte) (*cachedReference, error) {
	detector, digest, err := decodeReference(ctx, data)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := atomicfile.Write(cachePath, data, atomicfile.Options{Mode: 0600}); err != nil {
		return nil, fmt.Errorf("保存指纹参考库失败: %w", err)
	}
	return &cachedReference{Detector: detector, digest: digest}, nil
}

func loadReference(ctx context.Context, cfg *config.ConfigManager) (*cachedReference, time.Time, error) {
	cachePath, err := filepath.Abs(filepath.Join(DataDirectory, "data.bin"))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("解析指纹参考库路径失败：%w", err)
	}
	return loadReferenceAt(ctx, cachePath, time.Now(), func(ctx context.Context) ([]byte, error) {
		return downloadReference(ctx, cfg)
	})
}

func loadReferenceAt(ctx context.Context, cachePath string, now time.Time, download func(context.Context) ([]byte, error)) (*cachedReference, time.Time, error) {
	if err := os.MkdirAll(filepath.Dir(cachePath), 0700); err != nil {
		return nil, time.Time{}, fmt.Errorf("创建指纹参考库目录失败：%w", err)
	}
	info, err := os.Stat(cachePath)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return nil, time.Time{}, fmt.Errorf("读取指纹参考库状态失败：%w", err)
	}
	nextRefresh := now.Add(referenceMaxAge)
	if !missing {
		nextRefresh = info.ModTime().Add(referenceMaxAge)
	}
	if missing || !now.Before(nextRefresh) {
		data, err := download(ctx)
		if err := ctx.Err(); err != nil {
			return nil, time.Time{}, err
		}
		if err == nil {
			detector, err := decodeAndCache(ctx, cachePath, data)
			return detector, now.Add(referenceMaxAge), err
		}
		if missing {
			return nil, time.Time{}, fmt.Errorf("下载指纹参考库失败：%w", err)
		}
		log.Printf("[模型指纹-刷新] 下载参考库失败，继续使用缓存，1 小时后重试：%v", err)
		nextRefresh = now.Add(referenceRetryInterval)
	}
	cached, err := readReferenceFile(cachePath)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("读取指纹参考库失败：%w", err)
	}
	detector, digest, err := decodeReference(ctx, cached)
	if err != nil {
		return nil, time.Time{}, err
	}
	return &cachedReference{Detector: detector, digest: digest}, nextRefresh, nil
}

// SDK 未开放下载客户端注入，只使用其纯本地加载入口；除 loadReference 的过期刷新外无后台网络。
func decodeReference(ctx context.Context, data []byte) (detector *lmfpd.Detector, digest string, err error) {
	if len(data) < 4 {
		return nil, "", fmt.Errorf("指纹参考库缓存头不完整")
	}
	length := uint64(binary.LittleEndian.Uint32(data[:4]))
	if length == 0 || 4+length >= uint64(len(data)) {
		return nil, "", fmt.Errorf("指纹参考库缓存长度无效")
	}
	var version struct {
		BuiltAt string `json:"built_at"`
	}
	if err := json.Unmarshal(data[4:4+length], &version); err != nil {
		return nil, "", err
	}
	digest, err = referenceDigest(data, version.BuiltAt)
	if err != nil {
		return nil, "", err
	}
	dir, err := os.MkdirTemp("", "api-proxy-reference-")
	if err != nil {
		return nil, "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err = os.WriteFile(filepath.Join(dir, "unified_bank.json"), data[4:4+length], 0600); err != nil {
		return nil, "", err
	}
	if err = os.WriteFile(filepath.Join(dir, "shared_detector.bin"), data[4+length:], 0600); err != nil {
		return nil, "", err
	}
	if err = ctx.Err(); err != nil {
		return nil, "", err
	}
	detector, err = lmfpd.Load(ctx, lmfpd.LoadOptions{Sources: []string{dir}})
	return detector, digest, err
}

// referenceDigest 解析 SDK 缓存：4 字节小端长度 + manifest JSON + 评分数据，校验 shared_detector.bin 的 SHA-256 后返回摘要。
func referenceDigest(data []byte, builtAt string) (string, error) {
	if len(data) < 4 {
		return "", fmt.Errorf("指纹参考库缓存头不完整")
	}
	length := uint64(binary.LittleEndian.Uint32(data[:4]))
	if length == 0 || 4+length >= uint64(len(data)) {
		return "", fmt.Errorf("指纹参考库缓存长度无效")
	}
	var manifest struct {
		BuiltAt        string `json:"built_at"`
		Schema         string `json:"schema"`
		DetectorSchema string `json:"detector_schema"`
		Files          map[string]struct {
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data[4:4+length], &manifest); err != nil {
		return "", fmt.Errorf("解析指纹参考库版本信息失败：%w", err)
	}
	if manifest.Schema != "lmfpd-data-v1" || manifest.DetectorSchema != "shared-detector-v2" {
		return "", fmt.Errorf("指纹参考库格式不兼容，请升级检测 SDK")
	}
	if manifest.BuiltAt == "" || manifest.BuiltAt != builtAt {
		return "", fmt.Errorf("指纹参考库缓存与已加载版本不一致")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data[4+length:]))
	if !strings.EqualFold(manifest.Files["shared_detector.bin"].SHA256, digest) {
		return "", fmt.Errorf("指纹参考库 SHA-256 校验失败，缓存数据不完整或已变化")
	}
	return digest, nil
}
