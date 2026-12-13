package modelfingerprint

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 合成空模型库只验证缓存加载与刷新，不用于评分，也不访问真实参考源。
func referenceCacheFixture(t *testing.T, builtAt string) []byte {
	t.Helper()
	header, err := json.Marshal(map[string]any{
		"schema": "shared-detector-v2", "bank_built_at": builtAt,
		"model_ids": []string{}, "response_counts": []float64{},
	})
	require.NoError(t, err)
	detector := make([]byte, (4+len(header)+3)/4*4)
	binary.LittleEndian.PutUint32(detector, uint32(len(header)))
	copy(detector[4:], header)
	manifest, err := json.Marshal(map[string]any{
		"schema": "lmfpd-data-v1", "detector_schema": "shared-detector-v2",
		"built_at": builtAt, "models": []any{},
		"files": map[string]any{"shared_detector.bin": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(detector))}},
	})
	require.NoError(t, err)
	data := make([]byte, 4)
	binary.LittleEndian.PutUint32(data, uint32(len(manifest)))
	return append(append(data, manifest...), detector...)
}

func TestLoadReference_CacheRefresh(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name          string
		age           time.Duration
		missing       bool
		downloadErr   error
		wantDownloads int
		retryAfter    time.Duration
		wantError     bool
	}{
		{name: "fresh cache with old upstream build", age: time.Hour, retryAfter: referenceMaxAge - time.Hour},
		{name: "expires at seven days", age: referenceMaxAge, wantDownloads: 1, retryAfter: referenceMaxAge},
		{name: "missing cache", missing: true, wantDownloads: 1, retryAfter: referenceMaxAge},
		{name: "offline uses old cache and retries soon", age: referenceMaxAge, downloadErr: errors.New("offline"), wantDownloads: 1, retryAfter: referenceRetryInterval},
		{name: "missing cache offline fails", missing: true, downloadErr: errors.New("offline"), wantDownloads: 1, wantError: true},
		{name: "cancel does not fall back", age: referenceMaxAge, downloadErr: context.Canceled, wantDownloads: 1, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cachePath := filepath.Join(t.TempDir(), "data.bin")
			oldData := referenceCacheFixture(t, "2020-01-01T00:00:00Z")
			newData := referenceCacheFixture(t, "2026-12-01T00:00:00Z")
			if !tc.missing {
				require.NoError(t, os.WriteFile(cachePath, oldData, 0600))
				require.NoError(t, os.Chtimes(cachePath, now.Add(-tc.age), now.Add(-tc.age)))
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			detector, next, err := loadReferenceAt(ctx, cachePath, now, func(context.Context) ([]byte, error) {
				calls++
				if errors.Is(tc.downloadErr, context.Canceled) {
					cancel()
				}
				return newData, tc.downloadErr
			})
			require.Equal(t, tc.wantDownloads, calls)
			if tc.wantError {
				require.Error(t, err)
				if tc.downloadErr != nil {
					require.ErrorIs(t, err, tc.downloadErr)
				}
				require.Nil(t, detector)
				return
			}
			require.NoError(t, err)
			wantData, wantBuild := oldData, "2020-01-01T00:00:00Z"
			if calls > 0 && tc.downloadErr == nil {
				wantData, wantBuild = newData, "2026-12-01T00:00:00Z"
			}
			require.Equal(t, wantBuild, detector.BuiltAt())
			require.True(t, now.Add(tc.retryAfter).Equal(next), "next refresh: %s", next)
			actual, err := os.ReadFile(cachePath)
			require.NoError(t, err)
			require.Equal(t, wantData, actual)
			if tc.downloadErr != nil {
				info, err := os.Stat(cachePath)
				require.NoError(t, err)
				require.WithinDuration(t, now.Add(-tc.age), info.ModTime(), time.Second)
			}
		})
	}
}

func TestLoadReference_InvalidDataFails(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(fmt.Sprintf("stale=%v", stale), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "data.bin")
			original := referenceCacheFixture(t, "2020-01-01T00:00:00Z")
			if !stale {
				original = []byte("broken cache")
			}
			require.NoError(t, os.WriteFile(path, original, 0600))
			now := time.Now()
			if stale {
				require.NoError(t, os.Chtimes(path, now.Add(-referenceMaxAge), now.Add(-referenceMaxAge)))
			}
			detector, _, err := loadReferenceAt(context.Background(), path, now, func(context.Context) ([]byte, error) { return []byte("broken download"), nil })
			require.Error(t, err)
			require.Nil(t, detector)
			actual, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, original, actual)
		})
	}
}

func TestDecodeAndCache_WriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "directory")
	require.NoError(t, os.Mkdir(path, 0700))
	detector, err := decodeAndCache(context.Background(), path, referenceCacheFixture(t, "2020-01-01T00:00:00Z"))
	require.ErrorContains(t, err, "保存指纹参考库失败")
	require.Nil(t, detector)
}

func TestReference_RefreshSchedule(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	calls := 0
	first, second := &referenceFixture{}, &referenceFixture{}
	s := &Service{loadGate: make(chan struct{}, 1), now: func() time.Time { return now }}
	s.load = func(context.Context) (analyzer, time.Time, error) {
		calls++
		if calls == 1 {
			return first, now.Add(referenceRetryInterval), nil
		}
		return second, now.Add(referenceMaxAge), nil
	}
	loaded, err := s.reference(context.Background())
	require.NoError(t, err)
	require.Same(t, first, loaded)
	now = now.Add(referenceRetryInterval - time.Second)
	loaded, err = s.reference(context.Background())
	require.NoError(t, err)
	require.Same(t, first, loaded)
	require.Equal(t, 1, calls)
	now = now.Add(time.Second)
	loaded, err = s.reference(context.Background())
	require.NoError(t, err)
	require.Same(t, second, loaded)
	require.Equal(t, 2, calls)
	s.refreshAt = now
	s.load = func(context.Context) (analyzer, time.Time, error) { return nil, time.Time{}, context.Canceled }
	_, err = s.reference(context.Background())
	require.ErrorIs(t, err, context.Canceled)
	require.Same(t, second, s.detector)
}
