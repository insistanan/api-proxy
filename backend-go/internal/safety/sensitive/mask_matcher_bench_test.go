package sensitive

import (
	"strings"
	"testing"
)

func BenchmarkMaskOverlapping(b *testing.B) {
	text := "file prefix0123456789abcdef_suffix.txt tail"
	start := strings.Index(text, "0123456789abcdef")
	matches := []RedactionMatch{
		{Type: "API_TOKEN", Rule: "token", Original: text[start : start+16], Start: start, End: start + 16},
		{Type: "CUSTOM", Rule: "suffix", Original: "_suffix", Start: start + 16, End: start + 23},
	}
	vault := NewVault()
	for _, match := range matches {
		if _, err := vault.Mask(match.Original, []RedactionMatch{{Type: match.Type, Rule: match.Rule, Original: match.Original, Start: 0, End: len(match.Original)}}); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := vault.MaskOverlapping(text, matches); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		if _, err := vault.MaskOverlapping(text, matches); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMaskKnown(b *testing.B) {
	const original = "sk-test-0123456789abcdef"
	for _, scenario := range []string{"plain", "boundary", "placeholder", "embedded"} {
		b.Run(scenario, func(b *testing.B) {
			vault := NewVault()
			placeholder, err := vault.Mask(original, []RedactionMatch{{
				Type: "API_TOKEN", Rule: "api_key", Original: original, Start: 0, End: len(original),
			}})
			if err != nil {
				b.Fatal(err)
			}
			var text string
			switch scenario {
			case "plain":
				text = strings.Repeat("ordinary_variable = value; ", 256)
			case "boundary":
				text = strings.Repeat("token="+original+"; ", 64)
			case "placeholder":
				text = strings.Repeat("token="+placeholder+"; ", 64)
			case "embedded":
				text = strings.Repeat("prefix"+original+"_suffix.txt ", 64)
			}
			vault.MaskKnown(text)
			b.ReportAllocs()
			b.SetBytes(int64(len(text)))
			b.ResetTimer()
			for b.Loop() {
				vault.MaskKnown(text)
			}
		})
	}
}
