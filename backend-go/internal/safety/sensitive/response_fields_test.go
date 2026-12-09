package sensitive

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPlaceholderValidation_SharedBoundary(t *testing.T) {
	vault := NewVault()
	const original = "local-secret-value"
	placeholder, err := vault.Mask(original, []RedactionMatch{{Type: "SECRET", Original: original, Start: 0, End: len(original)}})
	if err != nil {
		t.Fatal(err)
	}
	legacy := "MASKED_SECRET_BBBBBBBBBBBBB_PRESERVE_EXACTLY"
	vault.mu.Lock()
	err = vault.addMappingLocked("legacy-secret", legacy)
	vault.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, text string
		reject     bool
	}{
		{"prefix_literal", "rg MASKED_", false},
		{"redacted_literal", "MASKED_SECRET_REDACTED", false},
		{"code_identifier", "MASKED_FOO_BAR", false},
		{"short_ambiguous_fragment", "MASKED_SECRET_ABC", false},
		{"registered", placeholder, false},
		{"legacy", legacy, false},
		{"unknown", "MASKED_SECRET_AAAAAAAAAAAAA_END", true},
		{"short_token", "MASKED_SECRET_AAAAAAAAAAAA_END", true},
		{"long_token", "MASKED_SECRET_AAAAAAAAAAAAAA_END", true},
		{"short_suffix", "MASKED_SECRET_AAAAAAAAAAAAA_EN", true},
		{"changed_alphabet", "MASKED_SECRET_AAAAAA0AAAAAA_EN", true},
		{"changed_case", "MASKED_secret_AAAAAAaAAAAAA_END", true},
		{"missing_suffix_13", "MASKED_SECRET_AAAAAAAAAAAAA", true},
		{"missing_suffix_separator", "MASKED_SECRET_AAAAAAAAAAAAAEND", true},
		{"extra_suffix", placeholder + "_EXTRA", true},
		{"missing_suffix", "MASKED_SECRET_AAAAAAAAAAAA", true},
		{"short_fragment_with_suffix", "MASKED_SECRET_ABC_END", true},
		{"left_glued", "prefix" + placeholder, true},
		{"right_glued", placeholder + "suffix", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"command": tc.text})
			if err != nil {
				t.Fatal(err)
			}
			for name, validate := range map[string]func() error{
				"request": func() error { return vault.ValidateRequestPlaceholders(tc.text) },
				"text":    func() error { return vault.ValidateToolText(tc.text) },
				"json":    func() error { return vault.ValidateToolJSON(body) },
			} {
				if err := validate(); (err != nil) != tc.reject {
					t.Errorf("%s reject=%v, err=%v", name, tc.reject, err)
				}
			}
			if !tc.reject {
				restored, err := vault.RestoreToolJSON(body)
				if err != nil {
					t.Fatal(err)
				}
				var got map[string]string
				if err := json.Unmarshal(restored, &got); err != nil {
					t.Fatal(err)
				}
				want := strings.ReplaceAll(strings.ReplaceAll(tc.text, placeholder, original), legacy, "legacy-secret")
				if got["command"] != want {
					t.Fatalf("restored=%q, want=%q", got["command"], want)
				}
			}
		})
	}
}

func TestToolJSONValidation_KeysAndEscapedValues(t *testing.T) {
	vault := NewVault()
	for _, body := range []string{
		`{"MASKED_":"literal","MASKED_SECRET_REDACTED":"ordinary"}`,
		`{"nested":"{\"command\":\"MASKED_FOO_BAR\"}"}`,
	} {
		if err := vault.ValidateToolJSON([]byte(body)); err != nil {
			t.Fatalf("普通源码字面量被拒绝: %v", err)
		}
	}
	for _, body := range []string{
		`{"MASKED_SECRET_AAAAAAAAAAAAA_END":"value"}`,
		`{"command":"\u004dASKED_SECRET_AAAAAAAAAAAAA_END"}`,
		`{"nested":"{\"command\":\"MASKED_SECRET_AAAAAAAAAAAA_EN\"}"}`,
	} {
		if err := vault.ValidateToolJSON([]byte(body)); err == nil {
			t.Fatalf("未授权/损坏占位符被放行: %s", body)
		}
	}
}

func TestSignedToolRestore_PlaceholderBoundary(t *testing.T) {
	for _, tc := range []struct {
		text   string
		reject bool
	}{
		{"rg MASKED_ MASKED_SECRET_REDACTED MASKED_FOO_BAR", false},
		{"MASKED_SECRET_AAAAAAAAAAAAA_END", true},
		{"MASKED_SECRET_AAAAAAAAAAAA_EN", true},
	} {
		t.Run(tc.text, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"thoughtSignature": "signed", "functionCall": map[string]any{"name": "shell", "args": map[string]string{"command": tc.text}}})
			if err != nil {
				t.Fatal(err)
			}
			restored, err := NewVault().RestoreJSON(body)
			if (err != nil) != tc.reject {
				t.Fatalf("reject=%v, err=%v", tc.reject, err)
			}
			if !tc.reject && string(restored) != string(body) {
				t.Fatalf("签名载荷被改写: %s", restored)
			}
		})
	}
}

func BenchmarkValidateToolText(b *testing.B) {
	vault := NewVault()
	const original = "local-secret-value"
	placeholder, err := vault.Mask(original, []RedactionMatch{{Type: "SECRET", Original: original, Start: 0, End: len(original)}})
	if err != nil {
		b.Fatal(err)
	}
	for name, text := range map[string]string{
		"plain":       strings.Repeat("ordinary code line; ", 64),
		"placeholder": strings.Repeat(placeholder+" ", 64),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := vault.ValidateToolText(text); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
