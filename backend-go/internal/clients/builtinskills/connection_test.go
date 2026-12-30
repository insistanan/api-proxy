package builtinskills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/infra/config"
)

func skillWorkspace(t *testing.T) (Local, string, *config.ConfigManager) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".api-proxy", "official")
	require.NoError(t, os.MkdirAll(dir, 0700))
	cfg, err := config.NewConfigManager(filepath.Join(home, ".config", "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	return Local{URL: "http://localhost:3000", Key: "local-test", ResearchDir: filepath.Join(home, "Research")}, dir, cfg
}

func TestEnsureLocalConnection_MigrateOnceAndKeepRemote(t *testing.T) {
	local, dir, cfg := skillWorkspace(t)
	original := cfg.GetOfficialSkillsSettings()
	next := original
	next.GenerateImage.Model = "current-model"
	changed, err := cfg.UpdateOfficialSkillsSettings(original, next)
	require.NoError(t, err)
	require.True(t, changed)
	image := filepath.Join(dir, "generate-image.json")
	require.NoError(t, os.WriteFile(image, []byte(`{"local":false,"url":"https://gateway.example/v1/","key":"remote-test","model":"old-model"}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web-research.json"), []byte(`{"mode":"deep"}`), 0600))
	require.NoError(t, EnsureLocalConnection(local, cfg))
	conn, raw, err := readConnection()
	require.NoError(t, err)
	require.False(t, conn.Local)
	require.Equal(t, "https://gateway.example", conn.URL)
	require.Equal(t, "remote-test", conn.Key)
	require.NotContains(t, string(raw), "model")
	settings := cfg.GetOfficialSkillsSettings()
	require.Equal(t, "current-model", settings.GenerateImage.Model)
	require.Equal(t, "deep", settings.WebResearch.Mode)
	require.NoError(t, os.WriteFile(image, []byte(`null`), 0600))
	local.Key = "rotated-test"
	require.NoError(t, EnsureLocalConnection(local, cfg))
	_, after, err := readConnection()
	require.NoError(t, err)
	require.Equal(t, raw, after)
}

func TestEnsureLocalConnection_RejectIncompleteMigration(t *testing.T) {
	local, dir, cfg := skillWorkspace(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "generate-image.json"), []byte(`{"local":false,"url":"https://one.example","key":"one-test","model":"example"}`), 0600))
	for _, invalid := range []string{`null`, `{"local":false}`, `{"local":false,"url":"https://two.example","key":"two-test"}`, `{"reads":0}`} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "web-research.json"), []byte(invalid), 0600))
		err := EnsureLocalConnection(local, cfg)
		require.Error(t, err)
		require.False(t, filetxn.Committed(err))
		require.Equal(t, config.DefaultOfficialSkillsSettings(), cfg.GetOfficialSkillsSettings())
		_, err = View("generate-image", local, cfg)
		require.Error(t, err)
		_, err = Save("generate-image", local, cfg, Edit{Revision: "missing"})
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(dir, "connection.json"))
	}
}

func TestSave_PreservesRelayPolicy(t *testing.T) {
	local, _, cfg := skillWorkspace(t)
	require.NoError(t, EnsureLocalConnection(local, cfg))
	previous := cfg.GetOfficialSkillsSettings()
	next := previous
	require.False(t, previous.AgentFlow.ShareHistory)
	next.AgentFlow = config.AgentFlowSkillSettings{AutoResume: true, ShareImages: true, ShareHistory: true}
	_, err := cfg.UpdateOfficialSkillsSettings(previous, next)
	require.NoError(t, err)
	input, err := View("generate-image", local, cfg)
	require.NoError(t, err)
	input.Model = "another-model"
	_, err = Save("generate-image", local, cfg, input)
	require.NoError(t, err)
	require.Equal(t, next.AgentFlow, cfg.GetOfficialSkillsSettings().AgentFlow)
}

func TestSave_OnlyReportChangedFilesOnBusinessFailure(t *testing.T) {
	local, dir, cfg := skillWorkspace(t)
	require.NoError(t, EnsureLocalConnection(local, cfg))
	previous := cfg.GetOfficialSkillsSettings()
	input, err := View("generate-image", local, cfg)
	require.NoError(t, err)
	// 阻止业务文件创建备份，两次保存都不能提交业务参数。
	backupDir := filepath.Join(filepath.Dir(local.ResearchDir), ".config", "backups")
	require.NoError(t, os.MkdirAll(backupDir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(backupDir, "settings"), []byte("blocked"), 0600))
	input.Model = "changed-model"
	_, err = Save("generate-image", local, cfg, input)
	require.ErrorContains(t, err, "备份")
	require.False(t, filetxn.Committed(err))
	input.DownloadProxy = "http://localhost:8888"
	_, err = Save("generate-image", local, cfg, input)
	var partial *filetxn.CommitError
	require.ErrorAs(t, err, &partial)
	require.Equal(t, []string{filepath.Join(dir, "connection.json")}, partial.Files)
	current, err := View("generate-image", local, cfg)
	require.NoError(t, err)
	require.Equal(t, input.DownloadProxy, current.DownloadProxy)
	require.Equal(t, previous.GenerateImage.Model, current.Model)
	require.NotEqual(t, input.Revision, current.Revision)
}

func TestSave_ConcurrentEditsShareOneRevision(t *testing.T) {
	local, _, cfg := skillWorkspace(t)
	require.NoError(t, EnsureLocalConnection(local, cfg))
	initial, err := View("generate-image", local, cfg)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			input := initial
			input.Model = name
			input.DownloadProxy = "https://" + name + ".example"
			<-start
			_, err := Save("generate-image", local, cfg, input)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, filetxn.ErrConflict)
	require.False(t, filetxn.Committed(second))
	current, err := View("web-research", local, cfg)
	require.NoError(t, err)
	require.Contains(t, []string{"first", "second"}, current.Model)
	require.Equal(t, "https://"+current.Model+".example", current.DownloadProxy)
}

func TestSave_RevisionCoversBusinessAndConnection(t *testing.T) {
	local, _, cfg := skillWorkspace(t)
	require.NoError(t, EnsureLocalConnection(local, cfg))
	previous := cfg.GetOfficialSkillsSettings()
	input, err := View("generate-image", local, cfg)
	require.NoError(t, err)
	require.True(t, input.HasKey)
	require.Empty(t, input.Key)
	input.Model = "example-image"
	input.Reads = 99
	saved, err := Save("generate-image", local, cfg, input)
	require.NoError(t, err)
	require.NotEqual(t, input.Revision, saved.Revision)
	require.Equal(t, previous.WebResearch, saved.WebResearchSkillSettings)
	require.Empty(t, saved.Key)
	_, err = Save("web-research", local, cfg, input)
	require.ErrorIs(t, err, filetxn.ErrConflict)
	_, err = cfg.UpdateOfficialSkillsSettings(previous, previous)
	require.ErrorIs(t, err, config.ErrConfigConflict)
	local.Key = "rotated-test"
	require.NoError(t, EnsureLocalConnection(local, cfg))
	_, err = Save("generate-image", local, cfg, saved)
	require.ErrorIs(t, err, filetxn.ErrConflict)
}
