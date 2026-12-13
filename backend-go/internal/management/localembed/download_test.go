package localembed

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestResumeAndVerify(t *testing.T) {
	// 仅验证传输与校验，使用本地临时文件代替模型权重。
	data := []byte("0123456789")
	want := file{int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "asset"), data, 0600))
	server := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	target := filepath.Join(t.TempDir(), "weight")
	require.NoError(t, os.WriteFile(target+".part", data[:3], 0600))
	get := func() error { return fetch(context.Background(), server.URL+"/asset", target, want, func(int64) {}) }
	require.NoError(t, get())
	require.NoError(t, verify(target, want))
	require.NoFileExists(t, target+".part")
	want.sum = "invalid"
	require.ErrorContains(t, get(), "校验失败")
	require.NoFileExists(t, target)
}
