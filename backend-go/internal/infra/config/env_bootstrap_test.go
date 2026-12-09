package config

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joho/godotenv"
	"github.com/stretchr/testify/require"
)

func TestLoadDotEnv_CreatesDefaultsAndPreservesExisting(t *testing.T) {
	for _, name := range []string{"PROXY_ACCESS_KEY", "PROXY_LOGIN_KEY", "PORT", "ENV", "ENABLE_WEB_UI", "LOG_TO_CONSOLE"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	path := filepath.Join(t.TempDir(), ".env")
	missingExecutableEnv := filepath.Join(t.TempDir(), ".env")
	paths := []string{missingExecutableEnv, path}
	loaded, err := loadDotEnvPaths(paths)
	require.NoError(t, err)
	require.Equal(t, []string{path}, loaded)
	require.NoFileExists(t, missingExecutableEnv)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, DefaultDotEnvContent, string(data))
	cfg, err := LoadEnvConfig()
	require.NoError(t, err)
	require.Equal(t, 3000, cfg.Port)
	require.Empty(t, cfg.AccessKey())
	require.Empty(t, cfg.LoginKey())
	require.True(t, cfg.EnableWebUI)
	require.True(t, cfg.IsProduction())
	require.False(t, cfg.LogToConsole)

	custom := "# keep\r\nPORT=3456\r\n"
	require.NoError(t, os.WriteFile(path, []byte(custom), 0o600))
	t.Setenv("PORT", "4567")
	_, err = loadDotEnvPaths(paths)
	require.NoError(t, err)
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, custom, string(data))
	require.Equal(t, "4567", os.Getenv("PORT"))
}

func TestLoadDotEnv_ExecutableEnvPreventsWorkingDirectoryCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	workingPath := filepath.Join(t.TempDir(), ".env")
	require.NoError(t, os.WriteFile(path, []byte("# existing\n"), 0o600))
	loaded, err := loadDotEnvPaths([]string{path, workingPath})
	require.NoError(t, err)
	require.Equal(t, []string{path}, loaded)
	require.NoFileExists(t, workingPath)
}

func TestLoadDotEnv_CreateFailureIsReturned(t *testing.T) {
	_, err := loadDotEnvPaths([]string{filepath.Join(t.TempDir(), "missing", ".env")})
	require.ErrorContains(t, err, "创建")
}

func TestSetupCredentials_FreshConfigSharesStateAndPersists(t *testing.T) {
	cfg := loginTestConfig(t)
	cfg.ProxyAccessKey = ""
	require.NoError(t, os.WriteFile(cfg.loginKeyState.path, []byte(DefaultDotEnvContent), 0o600))
	snapshot := cfg.Snapshot()
	access := `proxy-$PASSWORD-#-密码-"-secret`
	require.NoError(t, cfg.SetupLoginKey(access, "new-console-password"))
	require.Equal(t, access, cfg.AccessKey())
	require.Equal(t, access, snapshot.AccessKey())
	require.Equal(t, access, cfg.Current().ProxyAccessKey)
	require.Equal(t, "new-console-password", snapshot.LoginKey())
	values, err := godotenv.Read(cfg.loginKeyState.path)
	require.NoError(t, err)
	require.Equal(t, access, values["PROXY_ACCESS_KEY"])
	require.Equal(t, "new-console-password", values["PROXY_LOGIN_KEY"])
	require.Equal(t, "3000", values["PORT"])
	for name, value := range values {
		t.Setenv(name, value)
	}
	reloaded, err := LoadEnvConfig()
	require.NoError(t, err)
	require.Equal(t, access, reloaded.AccessKey())
	require.Equal(t, "new-console-password", reloaded.LoginKey())
}

func TestSetupCredentials_PartialConfigRequiresExistingLogin(t *testing.T) {
	cfg := loginTestConfig(t)
	cfg.ProxyAccessKey = ""
	cfg.ProxyLoginKey = "existing-console-password"
	require.NoError(t, os.WriteFile(cfg.loginKeyState.path, []byte("PROXY_ACCESS_KEY=\nPROXY_LOGIN_KEY=existing-console-password\n"), 0o600))
	require.ErrorIs(t, cfg.SetupLoginKey("new-proxy-key", "wrong-password"), ErrLoginSetupUnauthorized)
	require.Empty(t, cfg.AccessKey())
	require.NoError(t, cfg.SetupLoginKey("new-proxy-key", cfg.ProxyLoginKey))
	require.Equal(t, cfg.ProxyLoginKey, cfg.LoginKey())
}

func TestSetupCredentials_FailureDoesNotPublishEitherKey(t *testing.T) {
	cfg := loginTestConfig(t)
	cfg.ProxyAccessKey = ""
	for _, access := range []string{"", " space ", "line\nbreak", "your-secure-key"} {
		require.ErrorIs(t, cfg.SetupLoginKey(access, "new-console-password"), ErrAccessKeyInvalid)
	}
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, []byte("keep"), 0o600))
	cfg.loginKeyState.path = filepath.Join(blocker, ".env")
	require.Error(t, cfg.SetupLoginKey("new-proxy-key", "new-console-password"))
	require.Empty(t, cfg.AccessKey())
	require.Empty(t, cfg.LoginKey())
}

func TestSetupCredentials_ConcurrentFreshRequestsCommitOnePair(t *testing.T) {
	cfg := loginTestConfig(t)
	cfg.ProxyAccessKey = ""
	var successes atomic.Int32
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if cfg.SetupLoginKey("new-proxy-key", "new-console-password") == nil {
				successes.Add(1)
			}
			_ = cfg.AccessKey()
			_ = cfg.Current()
		})
	}
	workers.Wait()
	require.EqualValues(t, 1, successes.Load())
}
