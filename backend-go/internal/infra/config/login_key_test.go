package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joho/godotenv"
	"github.com/stretchr/testify/require"
)

func loginTestConfig(t *testing.T) *EnvConfig {
	t.Helper()
	cfg := DefaultEnvConfig()
	cfg.ProxyAccessKey = "existing-proxy-key"
	cfg.loginKeyState.path = filepath.Join(t.TempDir(), ".env")
	return cfg
}

func TestSetupLoginKey_PreservesEnvAndSurvivesReload(t *testing.T) {
	for _, initial := range []string{
		"# 保留注释\r\nPROXY_ACCESS_KEY=existing-proxy-key\r\nPORT=3456\r\n",
		"# 保留注释\nPROXY_ACCESS_KEY=existing-proxy-key\nPROXY_LOGIN_KEY=\n# 尚未设置\nPORT=3456\n",
	} {
		t.Run(initial, func(t *testing.T) {
			cfg := loginTestConfig(t)
			require.NoError(t, os.WriteFile(cfg.loginKeyState.path, []byte(initial), 0o600))
			snapshot := cfg.Snapshot()
			key := `console-$PASSWORD-#-密码-"-secret`
			require.NoError(t, cfg.SetupLoginKey(cfg.ProxyAccessKey, key))
			require.Equal(t, key, snapshot.LoginKey(), "已有快照必须立即看到新登录密码")
			written, err := os.ReadFile(cfg.loginKeyState.path)
			require.NoError(t, err)
			require.Contains(t, string(written), "# 保留注释")
			values, err := godotenv.Read(cfg.loginKeyState.path)
			require.NoError(t, err)
			require.Equal(t, key, values["PROXY_LOGIN_KEY"])
			require.Equal(t, cfg.ProxyAccessKey, values["PROXY_ACCESS_KEY"])
			require.Equal(t, "3456", values["PORT"])
			require.ErrorIs(t, cfg.SetupLoginKey(cfg.ProxyAccessKey, "another-console-secret"), ErrLoginAlreadyConfigured)
			after, err := os.ReadFile(cfg.loginKeyState.path)
			require.NoError(t, err)
			require.Equal(t, written, after)
		})
	}
}

func TestSetupLoginKey_RejectsInvalidAndExternalChanges(t *testing.T) {
	cfg := loginTestConfig(t)
	require.ErrorIs(t, cfg.SetupLoginKey("wrong", "new-console-password"), ErrLoginSetupUnauthorized)
	for _, key := range []string{"", "short", " trailing-space ", "newline-password\n", cfg.ProxyAccessKey, "your-separate-console-password"} {
		require.ErrorIs(t, cfg.SetupLoginKey(cfg.ProxyAccessKey, key), ErrLoginKeyInvalid)
	}
	require.NoFileExists(t, cfg.loginKeyState.path)
	require.Empty(t, cfg.LoginKey())
	require.NoError(t, os.WriteFile(cfg.loginKeyState.path, []byte("PROXY_LOGIN_KEY=external-password\n"), 0o600))
	require.ErrorContains(t, cfg.SetupLoginKey(cfg.ProxyAccessKey, "new-console-password"), "已存在浏览器密码")
	require.Empty(t, cfg.LoginKey())
}

func TestSetupLoginKey_WriteFailureDoesNotUnlockConsole(t *testing.T) {
	cfg := loginTestConfig(t)
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, []byte("keep"), 0o600))
	cfg.loginKeyState.path = filepath.Join(blocker, ".env")
	require.Error(t, cfg.SetupLoginKey(cfg.ProxyAccessKey, "new-console-password"))
	require.Empty(t, cfg.LoginKey())
}

func TestSetupLoginKey_ConcurrentRequestsOnlyCommitOnce(t *testing.T) {
	cfg := loginTestConfig(t)
	var successes atomic.Int32
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if cfg.SetupLoginKey(cfg.ProxyAccessKey, "new-console-password") == nil {
				successes.Add(1)
			}
			_ = cfg.LoginKey()
		})
	}
	workers.Wait()
	require.EqualValues(t, 1, successes.Load())
	data, err := os.ReadFile(cfg.loginKeyState.path)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(data), "PROXY_LOGIN_KEY="))
}

func TestLoadEnvConfig_LoginKeyOptional(t *testing.T) {
	t.Setenv("PROXY_ACCESS_KEY", "existing-proxy-key")
	t.Setenv("PROXY_LOGIN_KEY", "")
	cfg, err := LoadEnvConfig()
	require.NoError(t, err)
	require.Empty(t, cfg.LoginKey())
	require.Equal(t, "existing-proxy-key", cfg.ProxyAccessKey)
	t.Setenv("PROXY_LOGIN_KEY", "separate-console-password")
	cfg, err = LoadEnvConfig()
	require.NoError(t, err)
	require.Equal(t, "separate-console-password", cfg.LoginKey())
}
