package sensitive

import (
	"strings"
	"testing"
)

func registerKnown(t *testing.T, vault *Vault, original string) string {
	t.Helper()
	placeholder, err := vault.Mask(original, []RedactionMatch{{Type: "SECRET", Rule: "test", Original: original, Start: 0, End: len(original)}})
	if err != nil {
		t.Fatalf("登记原值失败: %v", err)
	}
	return placeholder
}

func TestMaskKnownReplacesAtIdentifierBoundaries(t *testing.T) {
	vault := NewVault()
	original := "abc12345"
	placeholder := registerKnown(t, vault, original)
	for _, text := range []string{
		"token=abc12345",
		"(abc12345)",
		"abc12345",
		"密码abc12345是",
		"a abc12345 b abc12345.",
	} {
		masked := vault.MaskKnown(text)
		if strings.Contains(masked, original) {
			t.Fatalf("边界处的已知原值必须替换: %q -> %q", text, masked)
		}
		if err := vault.ValidateRequestPlaceholders(masked); err != nil {
			t.Fatalf("替换结果必须通过占位符校验: %q -> %q: %v", text, masked, err)
		}
		if restored := vault.Restore(masked); restored != text {
			t.Fatalf("还原结果 = %q，期望 %q（占位符 %s）", restored, text, placeholder)
		}
	}
	if err := vault.Err(); err != nil {
		t.Fatalf("不应产生 Vault 错误: %v", err)
	}
}

func TestMaskKnownSkipsShortOriginalEmbeddedInIdentifier(t *testing.T) {
	vault := NewVault()
	registerKnown(t, vault, "abc12345")
	for _, text := range []string{
		"report abc12345678.txt",
		"xabc12345",
		"abc12345_suffix",
		"user_abc12345",
	} {
		masked := vault.MaskKnown(text)
		if masked != text {
			t.Fatalf("嵌入标识符的短原值不应替换: %q -> %q", text, masked)
		}
		if err := vault.ValidateRequestPlaceholders(masked); err != nil {
			t.Fatalf("跳过后不应产生粘连占位符: %q: %v", text, err)
		}
	}
	if err := vault.Err(); err != nil {
		t.Fatalf("短原值嵌入不应阻断: %v", err)
	}
}

func TestMaskKnown_MasksLongOriginalWithWholeIdentifier(t *testing.T) {
	const original = "sk-live-0123456789abcdef"
	for _, text := range []string{
		"prefix" + original,
		original + "_suffix",
		"文件 prefix" + original + "_suffix.txt",
		"(" + original + ") prefix" + original + "_suffix",
		"prefix" + original + "_" + original + "_suffix",
	} {
		t.Run(text, func(t *testing.T) {
			vault := NewVault()
			registerKnown(t, vault, original)
			masked := vault.MaskKnown(text)
			if err := vault.Err(); err != nil {
				t.Fatalf("长原值应连同完整标识符一起脱敏: %v", err)
			}
			if strings.Contains(masked, original) {
				t.Fatalf("脱敏结果包含敏感原值: %q", masked)
			}
			if err := vault.ValidateRequestPlaceholders(masked); err != nil {
				t.Fatalf("脱敏结果包含粘连占位符: %v", err)
			}
			if err := vault.ValidateToolText(masked); err != nil {
				t.Fatalf("脱敏结果不可安全交付: %v", err)
			}
			if restored := vault.Restore(masked); restored != text {
				t.Fatalf("标识符还原不一致: got=%q want=%q", restored, text)
			}
			if again := vault.MaskKnown(text); again != masked {
				t.Fatalf("完整标识符应复用稳定映射: got=%q want=%q", again, masked)
			}
			if again := vault.MaskKnown(masked); again != masked {
				t.Fatalf("已有占位符不应再次脱敏: got=%q want=%q", again, masked)
			}
		})
	}
}

func TestMaskKnownPunctuationEdgesDoNotRequireBoundary(t *testing.T) {
	vault := NewVault()
	original := "+8613800138000"
	registerKnown(t, vault, original)
	masked := vault.MaskKnown("tel" + original)
	if strings.Contains(masked, original) {
		t.Fatalf("首字节为标点的原值不应要求左边界: %q", masked)
	}
}

func TestMaskKnownPrefersLongestAndKeepsExistingPlaceholders(t *testing.T) {
	vault := NewVault()
	short := registerKnown(t, vault, "abc12345")
	long := registerKnown(t, vault, "abc12345.suffix")
	masked := vault.MaskKnown("a abc12345.suffix b abc12345 c")
	if strings.Count(masked, long) != 1 || strings.Count(masked, short) != 1 {
		t.Fatalf("应优先匹配最长原值: %q", masked)
	}
	if again := vault.MaskKnown(masked); again != masked {
		t.Fatalf("已有占位符不得再被掩码: %q -> %q", masked, again)
	}
}
