package skills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOfficialSkillConflictAndExplicitOverwrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	projectDir := t.TempDir()
	openCodeDir := filepath.Join(home, "opencode-skills")
	opts := LocationOptions{
		ProjectDir:        projectDir,
		OpenCodeSkillsDir: openCodeDir,
		PiSkillsDir:       filepath.Join(home, "pi-skills"),
	}
	filesV1 := map[string][]byte{"SKILL.md": []byte("# v1\n")}
	filesV2 := map[string][]byte{"SKILL.md": []byte("# v2\n")}

	// 1. 存在未托管同名目录时，InspectOfficial 报 conflictReason="unmanaged" 且返回 ExistingTargets，默认安装拒绝，overwrite=true 允许覆盖。
	require.NoError(t, os.MkdirAll(filepath.Join(projectDir, "web-research"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "web-research", "SKILL.md"), []byte("# custom"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(openCodeDir, "web-research"), 0o755))

	info, err := InspectOfficial(opts, "web-research", "1.1.0")
	require.NoError(t, err)
	require.True(t, info.Conflict)
	require.Equal(t, "unmanaged", info.ConflictReason)
	require.Equal(t, filepath.Join(projectDir, "web-research"), info.ProjectPath)
	require.Contains(t, info.ExistingTargets, "opencode")

	err = InstallOfficial(opts, nil, "web-research", "1.0.0", info.Revision, filesV1, false)
	require.Error(t, err)

	require.NoError(t, InstallOfficial(opts, nil, "web-research", "1.0.0", info.Revision, filesV1, true))

	// 2. 覆盖后状态清晰；运行期 __pycache__ / .pyc / .DS_Store 不触发误报冲突。
	require.NoError(t, os.MkdirAll(filepath.Join(projectDir, "web-research", "__pycache__"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "web-research", "__pycache__", "mod.cpython-312.pyc"), []byte("bytecode"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "web-research", ".DS_Store"), []byte("mac"), 0o644))

	afterInstall, err := InspectOfficial(opts, "web-research", "1.1.0")
	require.NoError(t, err)
	require.False(t, afterInstall.Conflict, "运行期缓存文件不应触发冲突")
	require.True(t, afterInstall.Update)
	require.Equal(t, "1.0.0", afterInstall.Installed)

	// 3. 真正修改文件后报 conflictReason="modified"，确认覆盖可升级至 v2。
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "web-research", "SKILL.md"), []byte("# locally edited"), 0o644))
	modified, err := InspectOfficial(opts, "web-research", "1.1.0")
	require.NoError(t, err)
	require.True(t, modified.Conflict)
	require.Equal(t, "modified", modified.ConflictReason)

	require.NoError(t, InstallOfficial(opts, nil, "web-research", "1.1.0", modified.Revision, filesV2, true))
	final, err := InspectOfficial(opts, "web-research", "1.1.0")
	require.NoError(t, err)
	require.False(t, final.Conflict)
	require.False(t, final.Update)
	require.Equal(t, "1.1.0", final.Installed)
}
