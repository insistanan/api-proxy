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

func TestRemoveRuntime_ProtectsModelsAndOtherFiles(t *testing.T) {
	root := t.TempDir()
	m := New(root)
	model := catalog[0]
	dir := filepath.Join(root, model.ID)
	require.NoError(t, os.Mkdir(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ready"), []byte(model.Revision), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "env"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "env", "managed"), []byte("env"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "other"), []byte("untouched"), 0600))
	require.ErrorContains(t, m.RemovePartial(model.ID), "请刷新")
	require.ErrorContains(t, m.RemoveRuntime(), "先卸载")
	n, err := m.RuntimeBytes(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	require.NoError(t, os.Remove(filepath.Join(dir, "ready")))
	part := filepath.Join(dir, "tokenizer.json.part")
	require.NoError(t, os.WriteFile(part, []byte("partial"), 0600))
	models, err := m.Models()
	require.NoError(t, err)
	require.True(t, models[0].Partial)
	require.NoError(t, m.RemoveRuntime())
	require.NoDirExists(t, filepath.Join(root, "env"))
	require.FileExists(t, filepath.Join(root, "other"))
	require.FileExists(t, part)
	require.NoError(t, m.Remove(model.ID))
	require.NoFileExists(t, part)
}
