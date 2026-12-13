package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/filetxn"
)

func setupSkillsTestEnv(t *testing.T) (projectDir string, homeDir string, opts LocationOptions) {
	t.Helper()
	root := t.TempDir()
	homeDir = filepath.Join(root, "home")
	projectDir = filepath.Join(root, "project-skills")
	require.NoError(t, os.MkdirAll(homeDir, 0700))
	require.NoError(t, os.MkdirAll(projectDir, 0700))

	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(homeDir, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(homeDir, ".codex"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(homeDir, ".pi", "agent"))

	opts = LocationOptions{
		OpenCodeSkillsDir: filepath.Join(homeDir, ".config", "opencode", "skills"),
		PiSkillsDir:       filepath.Join(homeDir, ".pi", "agent", "skills"),
		ProjectDir:        projectDir,
	}
	return projectDir, homeDir, opts
}

func writeTestSkill(t *testing.T, baseDir, name, body string) string {
	t.Helper()
	dir := filepath.Join(baseDir, name)
	require.NoError(t, os.MkdirAll(dir, 0700))
	content := "---\nname: " + name + "\ndescription: test " + name + "\n---\n\n" + body
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0600))
	return dir
}

func TestRemoteUpdatePreservesLocalChangesAndContinuesOtherAgents(t *testing.T) {
	projectDir, homeDir, opts := setupSkillsTestEnv(t)
	const name = "demo-skill"
	data := func(body string) map[string][]byte {
		return map[string][]byte{"SKILL.md": []byte("---\nname: demo-skill\ndescription: test\n---\n\n" + body)}
	}
	claudeDir := filepath.Join(homeDir, ".claude", "skills")
	codexDir := filepath.Join(homeDir, ".codex", "skills")
	origin := RemoteSource{Repository: "owner/repository", Path: "skills/demo-skill/SKILL.md", Commit: "old"}
	require.NoError(t, InstallRemote(opts, []Location{
		{Key: "claude-code", Path: claudeDir},
		{Key: "codex", Path: codexDir},
	}, name, data("旧上游"), nil, origin))

	installed, err := ProjectRemoteInstallations(projectDir)
	require.NoError(t, err)
	require.Equal(t, "old", installed[name].Source.Commit)
	revision := installed[name].Revision
	projectFile := filepath.Join(projectDir, name, "SKILL.md")
	claudeFile := filepath.Join(claudeDir, name, "SKILL.md")
	codexFile := filepath.Join(codexDir, name, "SKILL.md")
	require.NoError(t, os.WriteFile(projectFile, data("项目手改")["SKILL.md"], 0600))
	modified, err := installed[name].InspectLocal(projectDir, name)
	require.NoError(t, err)
	require.True(t, modified.LocalModified)
	require.NotEqual(t, modified.Source.LocalFiles["SKILL.md"], modified.LocalFiles["SKILL.md"])
	origin.Commit = "new"
	_, err = UpdateRemote(opts, name, revision, data("新上游"), nil, origin)
	require.ErrorIs(t, err, filetxn.ErrConflict)
	read := func(path string) string {
		contents, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(contents)
	}
	require.Contains(t, read(projectFile), "项目手改")
	require.Contains(t, read(codexFile), "旧上游")

	require.NoError(t, os.WriteFile(projectFile, data("旧上游")["SKILL.md"], 0600))
	require.NoError(t, os.WriteFile(claudeFile, data("Agent 手改")["SKILL.md"], 0600))
	report, err := UpdateRemote(opts, name, revision, data("新上游"), nil, origin)
	require.NoError(t, err)
	require.Equal(t, 1, report.Synced)
	require.Len(t, report.Errors, 1)
	require.Contains(t, report.Errors[0], "claude-code")
	require.Contains(t, read(projectFile), "新上游")
	require.Contains(t, read(codexFile), "新上游")
	require.Contains(t, read(claudeFile), "Agent 手改")
	installed, err = ProjectRemoteInstallations(projectDir)
	require.NoError(t, err)
	require.Equal(t, "new", installed[name].Source.Commit)
}

func TestToggleAgentAndSyncManifest(t *testing.T) {
	projectDir, homeDir, opts := setupSkillsTestEnv(t)

	// 创建项目 Skill（含 .backups 目录，不能复制到 Agent）
	skillDir := writeTestSkill(t, projectDir, "demo-skill", "v1")
	backupFile := filepath.Join(skillDir, backupsDirName, "20260801-120000.000000000", "translated.zh-CN.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(backupFile), 0700))
	require.NoError(t, os.WriteFile(backupFile, []byte("译文"), 0600))

	// 1. 启用 claude-code 和 pi
	manifest, err := ToggleAgent(opts, "demo-skill", "claude-code", true)
	require.NoError(t, err)
	require.Equal(t, []string{"claude-code"}, manifest.Skills["demo-skill"])

	manifest, err = ToggleAgent(opts, "demo-skill", "pi", true)
	require.NoError(t, err)
	require.Equal(t, []string{"claude-code", "pi"}, manifest.Skills["demo-skill"])

	claudeSkillFile := filepath.Join(homeDir, ".claude", "skills", "demo-skill", "SKILL.md")
	_, err = os.Stat(claudeSkillFile)
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(homeDir, ".claude", "skills", "demo-skill", backupsDirName))
	require.True(t, os.IsNotExist(err), ".backups 不应复制到 Agent 目录")

	// 2. 在 codex 放置未托管的其它 Skill，以及已在 manifest 中停用的 demo-skill
	codexDir := filepath.Join(homeDir, ".codex", "skills")
	writeTestSkill(t, codexDir, "unmanaged-skill", "keep me")
	writeTestSkill(t, codexDir, "demo-skill", "stale disabled copy")

	// 3. 修改 claude-code 的 ModTime，验证内容一致时 SyncManifestToAgents 不会重复拷贝
	oldTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(claudeSkillFile, oldTime, oldTime))

	report, err := SyncManifestToAgents(opts)
	require.NoError(t, err)
	require.Equal(t, 0, report.Synced)
	require.Equal(t, 0, report.Removed) // 同名但未托管的 codex 副本必须保留。
	require.FileExists(t, filepath.Join(codexDir, "demo-skill", "SKILL.md"))

	info, err := os.Stat(claudeSkillFile)
	require.NoError(t, err)
	require.True(t, info.ModTime().Equal(oldTime), "内容一致时不应重写文件")

	// 未在 manifest 中登记的 Skill 不得被清理
	_, err = os.Stat(filepath.Join(codexDir, "unmanaged-skill", "SKILL.md"))
	require.NoError(t, err)

	// 4. 更新项目 Skill 内容后再次同步，claude-code 与 pi 均应更新
	writeTestSkill(t, projectDir, "demo-skill", "v2")
	report, err = SyncManifestToAgents(opts)
	require.NoError(t, err)
	require.Equal(t, 2, report.Synced)

	updated, err := os.ReadFile(claudeSkillFile)
	require.NoError(t, err)
	require.Contains(t, string(updated), "v2")

	// 5. 停用 pi，应删除 pi 的副本并保留 manifest 键
	manifest, err = ToggleAgent(opts, "demo-skill", "pi", false)
	require.NoError(t, err)
	require.Equal(t, []string{"claude-code"}, manifest.Skills["demo-skill"])
	_, err = os.Stat(filepath.Join(homeDir, ".pi", "agent", "skills", "demo-skill"))
	require.True(t, os.IsNotExist(err))
}

func TestRepairMissingTargets_RecreatesDeletedCopyAndPreservesExistingCopy(t *testing.T) {
	project, home, opts := setupSkillsTestEnv(t)
	writeTestSkill(t, project, "demo-skill", "项目版本")
	claude := filepath.Join(home, ".claude", "skills")
	codex := filepath.Join(home, ".codex", "skills")
	existing := writeTestSkill(t, claude, "demo-skill", "未托管的同名版本")
	require.NoError(t, os.WriteFile(filepath.Join(existing, "old.txt"), []byte("旧资源"), 0600))

	_, err := ToggleAgent(opts, "demo-skill", "claude-code", true)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(existing, "old.txt"), "显式勾选应整目录覆盖")
	_, err = ToggleAgent(opts, "demo-skill", "codex", true)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(codex, "demo-skill")))
	writeTestSkill(t, claude, "demo-skill", "本机手改")

	report, err := RepairMissingTargets(opts)
	require.NoError(t, err)
	require.Empty(t, report.Errors)
	require.Equal(t, 1, report.Synced)
	codexContent, err := os.ReadFile(filepath.Join(codex, "demo-skill", "SKILL.md"))
	require.NoError(t, err)
	require.Contains(t, string(codexContent), "项目版本")
	claudeContent, err := os.ReadFile(filepath.Join(claude, "demo-skill", "SKILL.md"))
	require.NoError(t, err)
	require.Contains(t, string(claudeContent), "本机手改")
}

func TestCollectSkipsSystemAndPlugins(t *testing.T) {
	project, home, opts := setupSkillsTestEnv(t)
	writeTestSkill(t, filepath.Join(home, ".codex", "skills", ".system"), "builtin", "内置")
	plugins := filepath.Join(home, ".claude", "plugins")
	root := filepath.Join(plugins, "cache", "test")
	writeTestSkill(t, filepath.Join(root, "skills"), "plugin", "插件")
	raw, err := json.Marshal(map[string]any{"plugins": map[string]any{"test": []map[string]string{{"installPath": root}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(plugins, "installed_plugins.json"), raw, 0600))
	report, err := CollectMissing(opts)
	require.NoError(t, err)
	require.Zero(t, report.Imported)
	locs, err := Locations(opts)
	require.NoError(t, err)
	count := 0
	for _, loc := range locs {
		if !loc.ReadOnly {
			continue
		}
		items, err := Scan(loc, project)
		require.NoError(t, err)
		for _, item := range items {
			count++
			_, err = SaveTranslationBackup(project, item, []byte(item.SearchContent), BackupInput{Translated: "翻译"})
			require.NoError(t, err)
			require.NoDirExists(t, filepath.Join(project, item.Name))
		}
	}
	require.Equal(t, 2, count)
}

func TestCollectMissing_ArchivesNewSkillWithoutEnablingOrOverwriting(t *testing.T) {
	project, home, opts := setupSkillsTestEnv(t)
	existing := writeTestSkill(t, project, "existing", "库中的版本")
	claude := filepath.Join(home, ".claude", "skills")
	writeTestSkill(t, claude, "existing", "另一份版本")
	source := writeTestSkill(t, claude, "new-skill", "新资源")
	require.NoError(t, os.WriteFile(filepath.Join(source, "reference.txt"), []byte("完整资料"), 0600))
	manifest := Manifest{Version: 1, Skills: map[string][]string{"existing": {"codex"}}}
	require.NoError(t, WriteManifest(project, manifest))

	report, err := CollectMissing(opts)
	require.NoError(t, err)
	require.Empty(t, report.Errors)
	require.Equal(t, 1, report.Imported)
	require.FileExists(t, filepath.Join(project, "new-skill", "reference.txt"))
	actual, err := ReadManifest(project)
	require.NoError(t, err)
	require.Equal(t, manifest.Skills, actual.Skills)
	content, err := os.ReadFile(filepath.Join(existing, "SKILL.md"))
	require.NoError(t, err)
	require.Contains(t, string(content), "库中的版本")

	report, err = CollectMissing(opts)
	require.NoError(t, err)
	require.Empty(t, report.Errors)
	require.Zero(t, report.Imported)
}

func TestSyncManifestSkipsMissingProjectSkillWithoutDeletingAgentCopies(t *testing.T) {
	projectDir, homeDir, opts := setupSkillsTestEnv(t)

	require.NoError(t, WriteManifest(projectDir, Manifest{
		Version: 1,
		Skills: map[string][]string{
			"missing-skill": {"claude-code"},
		},
	}))

	claudeCopy := writeTestSkill(t, filepath.Join(homeDir, ".claude", "skills"), "missing-skill", "keep")
	codexCopy := writeTestSkill(t, filepath.Join(homeDir, ".codex", "skills"), "missing-skill", "also keep")

	report, err := SyncManifestToAgents(opts)
	require.NoError(t, err)
	require.Len(t, report.Errors, 1)
	require.Contains(t, report.Errors[0], "项目 Skill 不存在")
	require.Equal(t, 0, report.Removed)

	_, err = os.Stat(filepath.Join(claudeCopy, "SKILL.md"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(codexCopy, "SKILL.md"))
	require.NoError(t, err)
}

func TestManagedImportUpdatesEnabledTargetsAndPreservesLocalEdits(t *testing.T) {
	projectDir, homeDir, opts := setupSkillsTestEnv(t)
	locations, err := BaseLocations(opts)
	require.NoError(t, err)
	var selected []Location
	var project Location
	for _, location := range locations {
		if location.Key == "project" {
			project = location
		}
		if location.Key == "claude-code" || location.Key == "pi" {
			selected = append(selected, location)
		}
	}
	files := map[string][]byte{"SKILL.md": []byte("---\nname: demo\ndescription: demo\n---\nv1")}
	require.NoError(t, InstallManaged(opts, selected, "demo", files, nil))
	files["SKILL.md"] = []byte("---\nname: demo\ndescription: demo\n---\nv2")
	require.NoError(t, InstallManaged(opts, []Location{project}, "demo", files, nil))
	claudePath := filepath.Join(homeDir, ".claude", "skills", "demo", "SKILL.md")
	piPath := filepath.Join(homeDir, ".pi", "agent", "skills", "demo", "SKILL.md")
	for _, path := range []string{claudePath, piPath, filepath.Join(projectDir, "demo", "SKILL.md")} {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, files["SKILL.md"], raw)
	}
	local := []byte("---\nname: demo\ndescription: local\n---\nlocal edit")
	require.NoError(t, os.WriteFile(claudePath, local, 0600))
	report, err := SyncManifestToAgents(opts)
	require.NoError(t, err)
	require.Len(t, report.Errors, 1)
	require.Contains(t, report.Errors[0], "已被本地修改")
	raw, err := os.ReadFile(claudePath)
	require.NoError(t, err)
	require.Equal(t, local, raw)
}

func TestManifestRejectsCorruptionWithoutRewriting(t *testing.T) {
	for _, raw := range []string{"null", "", `{"version":0,"skills":{}}`, `{"version":1,"skills":{"demo":["typo"]}}`} {
		t.Run(raw, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, manifestFileName)
			require.NoError(t, os.WriteFile(path, []byte(raw), 0600))
			_, err := ReadManifest(root)
			require.Error(t, err)
			actual, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, raw, string(actual))
		})
	}
}
