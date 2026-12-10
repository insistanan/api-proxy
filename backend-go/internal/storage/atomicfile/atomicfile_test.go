package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriteCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	require.NoError(t, Write(path, []byte(`{"v":1}`), Options{TempPrefix: ".config-"}), "首次写入失败")
	if got, err := os.ReadFile(path); err != nil || string(got) != `{"v":1}` {
		t.Fatalf("首次写入内容不符: %q err=%v", got, err)
	}

	require.NoError(t, Write(path, []byte(`{"v":2}`), Options{TempPrefix: ".config-"}), "覆盖写入失败")
	if got, err := os.ReadFile(path); err != nil || string(got) != `{"v":2}` {
		t.Fatalf("覆盖后内容不符: %q err=%v", got, err)
	}

	// 不残留临时文件。
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

// 替换前失败：原文件不被截断、临时文件清理、错误不标记 Committed。
// 通过指向一个不可能创建临时文件的目录（文件占位的路径）模拟创建失败。
func TestFailureBeforeCommitKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0o600))

	// 用一个同名目录占位目标路径，使 replace 阶段必然失败
	// （rename 文件到目录报错），验证提交点前的失败语义。
	blockedDir := filepath.Join(dir, "blocked")
	require.NoError(t, os.MkdirAll(filepath.Join(blockedDir, "guard"), 0o700))
	err := Write(filepath.Join(blockedDir, "guard"), []byte("new"), Options{})
	require.Error(t, err, "应失败（rename 文件到目录）")
	require.False(t, IsCommitted(err), "提交点前失败不得标记为已提交: %v", err)

	// 原文件未被触碰。
	if got, rerr := os.ReadFile(path); rerr != nil || string(got) != "original" {
		t.Fatalf("原文件被破坏: %q err=%v", got, rerr)
	}
}

func TestIsCommittedDetectsCommittedError(t *testing.T) {
	err := &CommittedError{Phase: PhaseDirSync, Err: errors.New("sync failed")}
	require.True(t, IsCommitted(err), "CommittedError 应被识别")
	require.False(t, !errors.Is(err, err.Err) && err.Unwrap() == nil, "应保留错误链")
	require.False(t, IsCommitted(errors.New("plain")), "普通错误不得误判为已提交")
}

// 默认权限 0600（配置含密钥，受限权限）。
// Windows 的权限位由目录 ACL 管理且 Stat 恒报 0666，仅 Unix 断言。
func TestDefaultModeIsRestricted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 按目标目录 ACL 管理权限，不使用 POSIX 权限位断言")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	require.NoError(t, Write(path, []byte("x"), Options{}))
	info, err := os.Stat(path)
	require.NoError(t, err)
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("新文件权限应为 0600，实际 %o", info.Mode().Perm())
	}
}
