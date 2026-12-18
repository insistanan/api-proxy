package officialskills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/infra/config"
)

func TestOfficialSave_LegacyMergeAndConflictIsolation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgDir := t.TempDir()
	cfgManager, err := config.NewConfigManager(filepath.Join(cfgDir, "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfgManager.Close()) })

	// 准备旧版双文件（connection.json 尚不存在）。
	officialRoot := filepath.Join(home, ".api-proxy", "official")
	require.NoError(t, os.MkdirAll(officialRoot, 0o700))
	researchDir := filepath.Join(home, "ResearchNotes")
	legacyWR, err := json.Marshal(map[string]any{
		"local":   true,
		"saveDir": researchDir,
		"mode":    "deep",
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(officialRoot, "web-research.json"), legacyWR, 0o600))

	local := Local{
		URL:         "http://localhost:3000",
		Key:         "proxy-key-1",
		ResearchDir: filepath.Join(home, "DefaultResearch"),
	}

	// 先保存 generate-image 时，不应丢掉 web-research.json 中已有的 saveDir。
	imgView, err := View("generate-image", local, cfgManager.GetOfficialSkillsSettings())
	require.NoError(t, err)
	require.Equal(t, researchDir, imgView.SaveDir)

	imgView.Model = "gpt-image-1"
	imgView.DownloadProxy = "http://127.0.0.1:7897"
	savedImg, err := Save("generate-image", local, cfgManager, imgView)
	require.NoError(t, err)
	require.Equal(t, "gpt-image-1", savedImg.Model)
	require.Equal(t, researchDir, savedImg.SaveDir)
	require.Equal(t, "gpt-image-1", cfgManager.GetOfficialSkillsSettings().GenerateImage.Model)
	require.NotEmpty(t, savedImg.Revision)

	// 用过期 revision 保存时，连接文件冲突必须先被拦截，不得修改网关业务配置。
	stale := imgView
	stale.Model = "should-not-apply"
	_, err = Save("generate-image", local, cfgManager, stale)
	require.ErrorIs(t, err, filetxn.ErrConflict)
	require.Equal(t, "gpt-image-1", cfgManager.GetOfficialSkillsSettings().GenerateImage.Model)
}
