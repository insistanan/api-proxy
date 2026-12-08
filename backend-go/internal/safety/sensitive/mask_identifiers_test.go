package sensitive

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaskKnown_ExpandedIdentifierPreservesExistingPlaceholders(t *testing.T) {
	vault := NewVault()
	const original = "sk-test-0123456789abcdef"
	placeholder := registerKnown(t, vault, original)
	text := placeholder + " 文件 prefix" + original + "_suffix.txt " + placeholder
	masked := vault.MaskKnown(text)
	if err := vault.ValidateRequestPlaceholders(masked); err != nil {
		t.Fatal(err)
	}
	if strings.Count(masked, placeholder) != 2 || strings.Contains(masked, original) {
		t.Fatalf("完整占位符应保留，嵌入原值应脱敏: %q", masked)
	}
	want := original + " 文件 prefix" + original + "_suffix.txt " + original
	if got := vault.Restore(masked); got != want {
		t.Fatalf("还原不一致: got=%q want=%q", got, want)
	}
}

func TestMaskKnown_ExpandedIdentifierRejectsInvalidPlaceholders(t *testing.T) {
	const original = "sk-test-0123456789abcdef"
	for _, scenario := range []string{"unknown", "glued"} {
		t.Run(scenario, func(t *testing.T) {
			vault := NewVault()
			placeholder := registerKnown(t, vault, original)
			text := "prefix" + original + " MASKED_SECRET_AAAAAAAAAAAAA_END"
			if scenario == "glued" {
				text = "prefix" + original + "_" + placeholder
			}
			if got := vault.MaskKnown(text); got != text {
				t.Fatalf("非法占位符不能藏进新映射: %q", got)
			}
			if err := vault.Err(); err == nil || strings.Contains(err.Error(), original) {
				t.Fatalf("必须安全报错且不泄漏原值: %v", err)
			}
		})
	}
}

func TestMaskKnown_ExpandedIdentifierMergesOverlappingRanges(t *testing.T) {
	vault := NewVault()
	const first = "0123456789abcdef"
	const second = "_suffix.extension"
	registerKnown(t, vault, first)
	registerKnown(t, vault, second)
	text := "file prefix" + first + second + " tail"
	masked := vault.MaskKnown(text)
	if err := vault.ValidateRequestPlaceholders(masked); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(masked, first) || strings.Contains(masked, second) || strings.Count(masked, "MASKED_") != 1 {
		t.Fatalf("重叠的扩大区间必须合并且无泄露: %q", masked)
	}
	if got := vault.Restore(masked); got != text {
		t.Fatalf("还原不一致: got=%q want=%q", got, text)
	}
}

func TestMaskKnown_RepeatedOriginalsUseOneIdentifierMapping(t *testing.T) {
	vault := NewVault()
	const original = "0123456789abcdef"
	registerKnown(t, vault, original)
	text := "prefix_" + strings.Repeat(original+"_", 2048) + "suffix"
	masked := vault.MaskKnown(text)
	if err := vault.ValidateRequestPlaceholders(masked); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(masked, original) || strings.Count(masked, "MASKED_") != 1 {
		t.Fatalf("同一标识符的重复原值必须合并为一个映射: %q", masked)
	}
	for split := 0; split <= len(masked); split++ {
		restorer := NewStreamRestorer(vault)
		got := restorer.Feed(masked[:split]) + restorer.Feed(masked[split:]) + restorer.Flush()
		if got != text {
			t.Fatalf("完整标识符流式还原不一致: split=%d", split)
		}
	}
}

func TestMaskKnown_ExpandedIdentifierPersistsWithinAuthorizedScope(t *testing.T) {
	dir := t.TempDir()
	store, err := NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	const original = "sk-test-0123456789abcdef"
	seed := store.NewScopedVault(context.Background(), "test-session", nil)
	registerKnown(t, seed, original)
	if err := seed.CommitScope(); err != nil {
		t.Fatal(err)
	}
	vault := store.NewScopedVault(context.Background(), "test-session", nil)
	text := "prefix" + original + "_suffix"
	masked := vault.MaskKnown(text)
	if err := vault.ValidateRequestPlaceholders(masked); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(masked, original) {
		t.Fatal("已授权的历史原值必须脱敏")
	}
	if err := vault.CommitScope(); err != nil {
		t.Fatal(err)
	}
	next := store.NewScopedVault(context.Background(), "test-session", nil)
	if got := next.Restore(masked); got != text {
		t.Fatalf("后续请求必须能还原完整标识符: got=%q want=%q", got, text)
	}
	if got := next.MaskKnown(text); got != masked {
		t.Fatalf("后续请求必须复用相同映射: got=%q want=%q", got, masked)
	}
	other := store.NewScopedVault(context.Background(), "other-session", nil)
	if got := other.Restore(masked); got != masked {
		t.Fatal("完整标识符映射不得跨会话授权")
	}
}

func TestMaskKnown_ExpandedIdentifierFailsWhenMappingStoreUnavailable(t *testing.T) {
	dir := t.TempDir()
	store, err := NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	if err != nil {
		t.Fatal(err)
	}
	vault := store.NewVault(context.Background(), nil)
	const original = "sk-test-0123456789abcdef"
	registerKnown(t, vault, original)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	text := "prefix" + original + "_suffix"
	if got := vault.MaskKnown(text); got != text {
		t.Fatalf("映射失败不能返回部分改写结果: %q", got)
	}
	if err := vault.Err(); err == nil || strings.Contains(err.Error(), original) {
		t.Fatalf("映射失败必须安全报错: %v", err)
	}
}
