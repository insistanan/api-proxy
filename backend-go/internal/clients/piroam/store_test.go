package piroam

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"insistanan/api-proxy/internal/clients/filetxn"
)

func TestMutateProviders_RevisionBeforeMutation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	path, err := instanceModelsPath(DefaultInstance)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	store := NewStore("")
	for _, tc := range []struct {
		name     string
		raw      []byte
		revision string
		want     error
	}{
		{"空文件已被删除", nil, RevisionOfRaw([]byte{}), filetxn.ErrConflict},
		{"缺失文件已被创建", []byte{}, "", filetxn.ErrRevisionRequired},
		{"内容已变化", []byte(`{"providers":{}}`), RevisionOfRaw([]byte(`{}`)), filetxn.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.raw != nil {
				if err := os.WriteFile(path, tc.raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := store.MutateProviders(DefaultInstance, tc.revision, func(map[string]ProviderConfig) error {
				t.Fatal("不应基于失效修订修改供应商")
				return nil
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("期望 %v，得到 %v", tc.want, err)
			}
		})
	}
}
