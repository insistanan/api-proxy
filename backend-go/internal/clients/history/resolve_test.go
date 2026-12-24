package history

import (
	"path/filepath"
	"testing"
)

func TestResolve_RequiresUniqueClientSessionAndWorkspace(t *testing.T) {
	root := t.TempDir()
	items := []Session{
		{Agent: "codex", ID: "abc", Project: root, Key: "other-client"},
		{Agent: "claude", ID: "abc", Project: filepath.Join(root, "other"), Key: "other-project"},
		{Agent: "claude", ID: "abcd", Project: root, Key: "prefix"},
		{Agent: "claude", ID: "abc", Project: root, Key: "target"},
	}
	if _, err := matchSession(items[:3], "claude", "abc", root); err == nil {
		t.Fatal("误选相似会话")
	}
	if got, err := matchSession(items, "claude", "abc", root); err != nil || got.Key != "target" {
		t.Fatalf("定位失败：%+v %v", got, err)
	}
	if _, err := matchSession(append(items, items[3]), "claude", "abc", root); err == nil {
		t.Fatal("未拒绝歧义")
	}
}
